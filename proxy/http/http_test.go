package http

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRemoveHopByHopFields(t *testing.T) {
	header := http.Header{}
	header.Set("Connection", "Keep-Alive, X-Custom-Field")
	header.Set("Keep-Alive", "timeout=5")
	header.Set("X-Custom-Field", "secret")
	header.Set("Proxy-Authorization", "Basic secret")
	header.Set("Proxy-Authenticate", "Basic realm=test")
	header.Set("X-Keep", "visible")
	header.Set("Via", "1.0 upstream")

	RemoveHopByHopFields(header)

	for _, field := range []string{
		"Connection",
		"Keep-Alive",
		"X-Custom-Field",
		"Proxy-Authorization",
		"Proxy-Authenticate",
	} {
		if header.Get(field) != "" {
			t.Errorf("%s was not removed", field)
		}
	}
	if header.Get("X-Keep") != "visible" {
		t.Errorf("X-Keep was modified")
	}
	if header.Get("Via") != "1.0 upstream" {
		t.Errorf("Via was modified")
	}
}

func TestHandleOtherDoesNotFollowRedirect(t *testing.T) {
	var requestCount int
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		http.Redirect(w, r, "/final", http.StatusFound)
	}))
	defer origin.Close()

	proxy := &HTTPProxy{Transport: origin.Client().Transport}
	req := httptest.NewRequest(http.MethodGet, origin.URL+"/start", nil)
	w := httptest.NewRecorder()
	proxy.handleOther(w, req)

	if requestCount != 1 {
		t.Fatalf("origin request count = %d, want 1", requestCount)
	}
	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusFound)
	}
	if got := w.Header().Get("Location"); got != "/final" {
		t.Fatalf("Location = %q, want /final", got)
	}
}

func TestHandleOtherStripsProxyHeadersAndAddsVia(t *testing.T) {
	var authorization, custom, via string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Proxy-Authorization")
		custom = r.Header.Get("X-Custom-Field")
		via = r.Header.Get("Via")
		w.Header().Set("Proxy-Authenticate", "Basic realm=origin")
		w.Header().Set("Connection", "X-Response-Hop")
		w.Header().Set("X-Response-Hop", "secret")
		w.Header().Set("X-Keep", "visible")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer origin.Close()

	proxy := &HTTPProxy{Transport: origin.Client().Transport}
	req := httptest.NewRequest(http.MethodGet, origin.URL+"/", nil)
	req.Header.Set("Proxy-Authorization", "Basic secret")
	req.Header.Set("Connection", "X-Custom-Field")
	req.Header.Set("X-Custom-Field", "secret")
	w := httptest.NewRecorder()
	proxy.handleOther(w, req)

	if authorization != "" {
		t.Fatalf("Proxy-Authorization reached origin: %q", authorization)
	}
	if custom != "" {
		t.Fatalf("connection-listed field reached origin: %q", custom)
	}
	if !strings.Contains(via, "bxrx") {
		t.Fatalf("origin did not receive Via: %q", via)
	}
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusNoContent)
	}
	if got := w.Header().Get("Proxy-Authenticate"); got != "" {
		t.Fatalf("Proxy-Authenticate reached client: %q", got)
	}
	if got := w.Header().Get("X-Response-Hop"); got != "" {
		t.Fatalf("connection-listed response field reached client: %q", got)
	}
	if got := w.Header().Get("X-Keep"); got != "visible" {
		t.Fatalf("X-Keep = %q, want visible", got)
	}
	if got := w.Header().Get("Via"); !strings.Contains(got, "bxrx") {
		t.Fatalf("client did not receive Via: %q", got)
	}
}

func TestHandleOtherFlushesStreamingBody(t *testing.T) {
	release := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "hello")
		w.(http.Flusher).Flush()
		<-release
	}))
	defer origin.Close()
	defer close(release)

	proxyServer := httptest.NewServer(&HTTPProxy{Transport: origin.Client().Transport})
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("did not receive response before origin handler returned: %v", err)
	}
	defer resp.Body.Close()
	buf := make([]byte, len("hello"))
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(buf) != "hello" {
		t.Fatalf("body = %q, want hello", buf)
	}
}

func TestHandleConnectPreservesBufferedData(t *testing.T) {
	result := make(chan string, 2)
	proxy := &HTTPProxy{
		Relay: func(c net.Conn, addr string) {
			result <- addr
			buf := make([]byte, len("early"))
			if _, err := io.ReadFull(c, buf); err != nil {
				result <- "error: " + err.Error()
				return
			}
			result <- string(buf)
		},
	}
	server := httptest.NewServer(proxy)
	defer server.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\nearly")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if len(resp.TransferEncoding) != 0 {
		t.Fatalf("CONNECT response has Transfer-Encoding: %v", resp.TransferEncoding)
	}
	if got := receiveString(t, result); got != "example.com:443" {
		t.Fatalf("relay address = %q, want example.com:443", got)
	}
	if got := receiveString(t, result); got != "early" {
		t.Fatalf("relay read %q, want early", got)
	}
}

func TestHandleConnectNilRelayReturnsServiceUnavailable(t *testing.T) {
	server := httptest.NewServer(&HTTPProxy{})
	defer server.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}
}

func TestHandleConnectRelayOwnsConnection(t *testing.T) {
	conns := make(chan net.Conn, 1)
	server := httptest.NewServer(&HTTPProxy{
		Relay: func(c net.Conn, addr string) {
			conns <- c
		},
	})
	defer server.Close()

	client, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := io.WriteString(client, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	relayed := receiveConn(t, conns)
	defer relayed.Close()
	if _, err := relayed.Write([]byte("still open")); err != nil {
		t.Fatalf("relay connection was closed: %v", err)
	}
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, len("still open"))
	if _, err := io.ReadFull(client, buf); err != nil {
		t.Fatalf("read relayed bytes: %v", err)
	}
	if string(buf) != "still open" {
		t.Fatalf("relayed bytes = %q, want still open", buf)
	}
}

func receiveConn(t *testing.T, ch <-chan net.Conn) net.Conn {
	t.Helper()
	select {
	case c := <-ch:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for relay connection")
		return nil
	}
}

func TestHandleOtherUpgrade(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "echo") {
			http.Error(w, "upgrade required", http.StatusBadRequest)
			return
		}
		h, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
			return
		}
		c, rw, err := h.Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		if _, err := io.WriteString(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n"); err != nil {
			return
		}
		if err := rw.Flush(); err != nil {
			return
		}
		buf := make([]byte, len("ping"))
		if _, err := io.ReadFull(rw, buf); err != nil {
			return
		}
		if _, err := rw.Write(buf); err != nil {
			return
		}
		rw.Flush()
	}))
	defer origin.Close()

	proxyServer := httptest.NewServer(&HTTPProxy{Transport: origin.Client().Transport})
	defer proxyServer.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(proxyServer.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	request := fmt.Sprintf("GET %s/ HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n",
		origin.URL, strings.TrimPrefix(origin.URL, "http://"))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("read upgrade response: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusSwitchingProtocols)
	}
	if got := resp.Header.Get("Upgrade"); got != "echo" {
		t.Fatalf("Upgrade = %q, want echo", got)
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("ping"))
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("read echoed bytes: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echoed bytes = %q, want ping", buf)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial 10.0.0.1:1080: secret")
}

func TestHandleOtherHidesUpstreamError(t *testing.T) {
	proxy := &HTTPProxy{Transport: failingTransport{}}
	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	w := httptest.NewRecorder()
	proxy.handleOther(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusBadGateway)
	}
	body := w.Body.String()
	if strings.Contains(body, "10.0.0.1") || strings.Contains(body, "secret") {
		t.Fatalf("upstream error leaked to client: %q", body)
	}
}

func receiveString(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for relay result")
		return ""
	}
}
