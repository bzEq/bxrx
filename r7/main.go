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

	"github.com/bzEq/bxrx/core"
	h1p "github.com/bzEq/bxrx/proxy/http"
	"github.com/bzEq/bxrx/relayer"
)

var options relayer.Options

func proxyLocalHTTP(be core.Backend) {
	socksProxyURL, err := url.Parse("socks5://" + options.LocalAddr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fe := relayer.NewHTTPProxyFE()
	proxy := &h1p.HTTPProxy{
		Transport: &http.Transport{Proxy: http.ProxyURL(socksProxyURL)},
		Relay:     fe.Capture,
	}
	server := &http.Server{Handler: proxy}
	ln, err := net.Listen("tcp", options.LocalHTTPProxy)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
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
		if options.LocalHTTPProxy != "" {
			go proxyLocalHTTP(be)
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
	flag.StringVar(&options.LocalHTTPProxy, "http_proxy", "", "Enable this relayer serving as http proxy")
	flag.Parse()
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	if !debug {
		log.SetOutput(io.Discard)
	}
	relay()
}
