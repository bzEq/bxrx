package main

import (
	"net"
	"strings"
	"testing"
)

func TestLocalSocksAddrUsesActualPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	addr := localSocksAddr(ln)
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("localSocksAddr(%q) = %q: %v", ln.Addr(), addr, err)
	}
	if port == "0" {
		t.Fatalf("localSocksAddr returned port 0: %q", addr)
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("localSocksAddr = %q, want loopback address", addr)
	}
}

func TestLocalSocksAddrReplacesUnspecifiedHost(t *testing.T) {
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	addr := localSocksAddr(ln)
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("localSocksAddr(%q) = %q: %v", ln.Addr(), addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		t.Fatalf("localSocksAddr = %q, want loopback address", addr)
	}
}

func TestNewHTTPTransportConfig(t *testing.T) {
	direct := newHTTPTransport("")
	if direct.Proxy != nil {
		t.Fatal("direct transport unexpectedly has a proxy")
	}
	if direct.DialContext != nil {
		t.Fatal("transport should use the default dialer")
	}
	if direct.TLSHandshakeTimeout != 0 || direct.ResponseHeaderTimeout != 0 ||
		direct.ExpectContinueTimeout != 0 || direct.IdleConnTimeout != 0 {
		t.Fatal("transport should not set timeouts")
	}
	if !direct.DisableCompression {
		t.Fatal("transport should not transparently decompress responses")
	}

	proxied := newHTTPTransport("127.0.0.1:1080")
	if proxied.Proxy == nil {
		t.Fatal("socks transport has no proxy function")
	}
}
