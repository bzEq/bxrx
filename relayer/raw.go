// Copyright (c) 2024 Kai Luo <gluokai@gmail.com>. All rights reserved.

package relayer

import (
	"log"
	"net"
	"time"

	"github.com/bzEq/bxrx/core"
)

const (
	DIAL_TIMEOUT      = 10 * time.Second
	HANDSHAKE_TIMEOUT = 10 // seconds
)

type Options struct {
	LocalAddr      string
	LocalHTTPProxy string
	NextHop        string
}

type TCPBE struct{}

func (self *TCPBE) Dial(addr string) (ch chan core.DialResult) {
	ch = make(chan core.DialResult)
	go func() {
		c, err := net.DialTimeout("tcp", addr, DIAL_TIMEOUT)
		if err != nil {
			log.Println(err)
			close(ch)
			return
		}
		log.Println("Relaying to", addr, "at", c.LocalAddr())
		ch <- core.DialResult{core.NewRawNetPort(c)}
	}()
	return
}
