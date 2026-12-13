// Copyright (c) 2024 Kai Luo <gluokai@gmail.com>. All rights reserved.

package main

import (
	crand "crypto/rand"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/bzEq/bxrx/core"
	h1p "github.com/bzEq/bxrx/proxy/http"
	"github.com/bzEq/bxrx/relayer"
)

var options relayer.Options

const (
	httpProxyDialTimeout      = 10 * time.Second
	httpProxyHandshakeTimeout = 10 * time.Second
)

func newHTTPTransport(socksAddr string) *http.Transport {
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: httpProxyDialTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   httpProxyHandshakeTimeout,
		ResponseHeaderTimeout: httpProxyDialTimeout,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       90 * time.Second,
		// A forward proxy should not add Accept-Encoding or transparently
		// decompress responses on behalf of the client.
		DisableCompression: true,
	}
	if socksAddr != "" {
		socksProxyURL := &url.URL{Scheme: "socks5", Host: socksAddr}
		transport.Proxy = http.ProxyURL(socksProxyURL)
	}
	return transport
}

func localSocksAddr(ln net.Listener) string {
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return ln.Addr().String()
	}
	host := addr.IP.String()
	if addr.IP == nil || addr.IP.IsUnspecified() {
		if addr.IP != nil && addr.IP.To4() == nil {
			host = "::1"
		} else {
			host = "127.0.0.1"
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(addr.Port))
}

func warnIfExposed(addr net.Addr) {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || tcp.IP == nil || tcp.IP.IsLoopback() {
		return
	}
	fmt.Fprintln(os.Stderr, "WARNING: HTTP proxy has no authentication; listening on", addr)
}

func proxyLocalHTTP(be core.Backend, socksAddr string) {
	fe := relayer.NewHTTPProxyFE()
	proxy := &h1p.HTTPProxy{
		Transport: newHTTPTransport(socksAddr),
		Relay:     fe.Capture,
	}
	server := &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: httpProxyDialTimeout,
		IdleTimeout:       90 * time.Second,
	}
	ln, err := net.Listen("tcp", options.LocalHTTPProxy)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	warnIfExposed(ln.Addr())
	log.Println("Starting http proxy on", options.LocalHTTPProxy)
	go func() {
		if err := server.Serve(ln); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}()
	if err := core.NewRelayer(fe, be).Relay(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func relay() {
	log.Println("Listening on", options.LocalAddr)
	ln, err := net.Listen("tcp", options.LocalAddr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer ln.Close()
	var fe core.Frontend
	var be core.Backend
	pipeline := &relayer.Pipeline{}
	if options.NextHop == "" {
		fe = relayer.NewWrapFE(ln.(*net.TCPListener), pipeline)
		be = &relayer.TCPBE{}
	} else {
		fe = relayer.NewSocks5FE(ln.(*net.TCPListener))
		log.Println("Backend is connecting to", options.NextHop)
		be = relayer.NewWrapBE(options.NextHop, pipeline)
	}
	if options.LocalHTTPProxy != "" {
		if options.NextHop == "" {
			// Direct mode: non-CONNECT requests use a direct transport while
			// CONNECT tunnels use TCPBE.
			go proxyLocalHTTP(be, "")
		} else {
			// Use the actual listener address so -l :0 also works.
			go proxyLocalHTTP(be, localSocksAddr(ln))
		}
	}
	r := core.NewRelayer(fe, be)
	if err := r.Relay(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func main() {
	var seed int64
	if err := binary.Read(crand.Reader, binary.BigEndian, &seed); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	rand.Seed(seed)
	var debug bool
	flag.BoolVar(&debug, "debug", false, "Enable debug logging")
	flag.StringVar(&options.LocalAddr, "l", "localhost:1080", "Listen address of this relayer")
	flag.StringVar(&options.NextHop, "n", "", "Address of next-hop relayer")
	flag.StringVar(&options.LocalHTTPProxy, "http_proxy", "", "Enable this relayer serving as http proxy (no authentication; prefer a loopback address)")
	flag.Parse()
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	if !debug {
		log.SetOutput(io.Discard)
	}
	relay()
}
