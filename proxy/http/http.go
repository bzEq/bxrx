package http

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
)

// See https://www.rfc-editor.org/rfc/rfc9110.html#field.connection
var HopByHopFields = []string{
	"Connection",
	"Proxy-Connection",
	"Keep-Alive",
	"TE",
	"Transfer-Encoding",
	"Upgrade",
	"Proxy-Authorization",
	"Proxy-Authenticate",
}

func RemoveHopByHopFields(header http.Header) {
	connectionValues := header.Values("Connection")
	for _, f := range HopByHopFields {
		header.Del(f)
	}
	// Connection can name additional hop-by-hop fields. Remove them after
	// deleting Connection itself, otherwise the names are no longer available.
	for _, value := range connectionValues {
		for _, field := range strings.Split(value, ",") {
			field = http.CanonicalHeaderKey(strings.TrimSpace(field))
			if field != "" {
				header.Del(field)
			}
		}
	}
}

const viaValue = "1.1 bxrx"

func addVia(header http.Header) {
	if header == nil {
		return
	}
	header.Add("Via", viaValue)
}

func headerHasToken(header http.Header, name, token string) bool {
	for _, value := range header.Values(name) {
		for _, field := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(field), token) {
				return true
			}
		}
	}
	return false
}

func isUpgradeRequest(req *http.Request) bool {
	if req.Header.Get("Upgrade") == "" {
		return false
	}
	return headerHasToken(req.Header, "Connection", "upgrade") ||
		headerHasToken(req.Header, "Proxy-Connection", "upgrade")
}

// preserveUpgradeFields removes the other hop-by-hop fields but keeps the
// Upgrade handshake required to establish a WebSocket-style tunnel.
func preserveUpgradeFields(header http.Header) {
	upgrade := strings.Join(header.Values("Upgrade"), ", ")
	if upgrade == "" {
		return
	}
	RemoveHopByHopFields(header)
	header.Set("Connection", "Upgrade")
	header.Set("Upgrade", upgrade)
}

type bufferedConn struct {
	net.Conn
	buf []byte
}

func (self *bufferedConn) Read(p []byte) (int, error) {
	if len(self.buf) > 0 {
		n := copy(p, self.buf)
		self.buf = self.buf[n:]
		return n, nil
	}
	return self.Conn.Read(p)
}

func (self *bufferedConn) CloseRead() error {
	if c, ok := self.Conn.(interface{ CloseRead() error }); ok {
		return c.CloseRead()
	}
	return nil
}

func (self *bufferedConn) CloseWrite() error {
	if c, ok := self.Conn.(interface{ CloseWrite() error }); ok {
		return c.CloseWrite()
	}
	return nil
}

// wrapBufferedConn preserves data that net/http has already consumed into its
// bufio.Reader while parsing the request headers.
func wrapBufferedConn(c net.Conn, r *bufio.Reader) (net.Conn, error) {
	if r == nil || r.Buffered() == 0 {
		return c, nil
	}
	data := make([]byte, r.Buffered())
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	return &bufferedConn{Conn: c, buf: data}, nil
}

type flushWriter struct {
	w io.Writer
	f http.Flusher
}

func (self flushWriter) Write(p []byte) (int, error) {
	n, err := self.w.Write(p)
	if err == nil {
		self.f.Flush()
	}
	return n, err
}

type HTTPProxy struct {
	Transport http.RoundTripper
	// Relay takes ownership of c and is responsible for closing it.
	Relay func(c net.Conn, raddr string)
}

func (self *HTTPProxy) handleConnect(w http.ResponseWriter, req *http.Request) {
	h, ok := w.(http.Hijacker)
	if !ok {
		log.Println(fmt.Errorf("Hijacking not supported"))
		http.Error(w, "Hijacking not supported", http.StatusInternalServerError)
		return
	}
	if self.Relay == nil {
		log.Println("Nil relay function, failed relaying to", req.Host)
		http.Error(w, "Proxy relay unavailable", http.StatusServiceUnavailable)
		return
	}
	c, rw, err := h.Hijack()
	if err != nil {
		log.Println(err)
		http.Error(w, "Hijack failed", http.StatusServiceUnavailable)
		return
	}
	handedOff := false
	defer func() {
		if !handedOff {
			c.Close()
		}
	}()
	// Write the tunnel response directly. Writing it through ResponseWriter
	// makes net/http add Transfer-Encoding: chunked, which is invalid for a
	// successful CONNECT response.
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		log.Println(err)
		return
	}
	var reader *bufio.Reader
	if rw != nil {
		reader = rw.Reader
	}
	relayConn, err := wrapBufferedConn(c, reader)
	if err != nil {
		log.Println(err)
		return
	}
	// Relay takes ownership of the connection. In r7 the callback only
	// enqueues the port for core.Relayer, which closes it when the tunnel ends.
	handedOff = true
	self.Relay(relayConn, req.Host)
}

func copyHeader(dst, src http.Header) {
	for k, vv := range src {
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func writeUpgradeResponse(c net.Conn, resp *http.Response) error {
	var b bytes.Buffer
	status := resp.Status
	if status == "" {
		status = fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	fmt.Fprintf(&b, "HTTP/1.1 %s\r\n", status)
	if err := resp.Header.Write(&b); err != nil {
		return err
	}
	b.WriteString("\r\n")
	_, err := c.Write(b.Bytes())
	return err
}

func (self *HTTPProxy) handleUpgrade(w http.ResponseWriter, resp *http.Response) {
	origin, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		log.Println("Upgrade response body is not read-write")
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		log.Println("Hijacking not supported")
		http.Error(w, "Hijacking not supported", http.StatusInternalServerError)
		return
	}
	c, rw, err := h.Hijack()
	if err != nil {
		log.Println(err)
		http.Error(w, "Hijack failed", http.StatusServiceUnavailable)
		return
	}
	defer c.Close()
	defer origin.Close()
	resp.Header.Del("Content-Length")
	if err := writeUpgradeResponse(c, resp); err != nil {
		log.Println(err)
		return
	}
	var reader *bufio.Reader
	if rw != nil {
		reader = rw.Reader
	}
	client, err := wrapBufferedConn(c, reader)
	if err != nil {
		log.Println(err)
		return
	}
	done := make(chan struct{}, 2)
	go func() {
		if _, err := io.Copy(origin, client); err != nil {
			log.Println(err)
		}
		done <- struct{}{}
	}()
	go func() {
		if _, err := io.Copy(client, origin); err != nil {
			log.Println(err)
		}
		done <- struct{}{}
	}()
	<-done
	// Closing both sides unblocks the other copy direction.
	origin.Close()
	c.Close()
	<-done
}

func (self *HTTPProxy) handleOther(w http.ResponseWriter, req *http.Request) {
	// To avoid 'Request.RequestURI can't be set in client requests' error.
	req.RequestURI = ""
	upgrade := isUpgradeRequest(req)
	if upgrade {
		preserveUpgradeFields(req.Header)
	} else {
		RemoveHopByHopFields(req.Header)
	}
	addVia(req.Header)
	client := &http.Client{
		Transport: self.Transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Println(err)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if upgrade && resp.StatusCode == http.StatusSwitchingProtocols {
		preserveUpgradeFields(resp.Header)
		addVia(resp.Header)
		self.handleUpgrade(w, resp)
		return
	}
	RemoveHopByHopFields(resp.Header)
	addVia(resp.Header)
	copyHeader(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}
	dst := io.Writer(w)
	if canFlush {
		dst = flushWriter{w, flusher}
	}
	if _, err := io.Copy(dst, resp.Body); err != nil {
		log.Println(err)
	}
}

// Modified from
// https://www.sobyte.net/post/2021-09/https-proxy-in-golang-in-less-than-100-lines-of-code/
func (self *HTTPProxy) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodConnect {
		self.handleConnect(w, req)
	} else {
		self.handleOther(w, req)
	}
}
