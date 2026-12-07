package relayer

import (
	"bytes"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/bzEq/bxrx/core"
)

func TestHTTPInternalError(t *testing.T) {
	buf := &bytes.Buffer{}
	dec := &HTTP500WrapPass{
		Pass:   nil,
		Writer: buf,
		mu:     &sync.Mutex{},
	}
	if err := dec.return500(); err != nil {
		t.Fatal(err)
	}
	s := string(buf.Bytes())
	if !strings.HasPrefix(s, "HTTP/1.1 500") {
		t.Log(s)
		t.Fail()
	}
}

func TestPipelineRoundTrip(t *testing.T) {
	p0, p1 := net.Pipe()
	defer p0.Close()
	defer p1.Close()
	a := (&Pipeline{}).FromConn(p0)
	b := (&Pipeline{}).FromConn(p1)

	for _, size := range []int{1, 32, 1024, 256 << 10} {
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte(i)
		}
		for _, dir := range []struct {
			name string
			from core.Port
			to   core.Port
		}{
			{"a->b", a, b},
			{"b->a", b, a},
		} {
			sendErr := make(chan error, 1)
			go func() {
				sendErr <- dir.from.Pack(core.FromSlice(append([]byte(nil), payload...)))
			}()
			var got core.IoVec
			if err := dir.to.Unpack(&got); err != nil {
				t.Fatalf("%s size %d: %v", dir.name, size, err)
			}
			if err := <-sendErr; err != nil {
				t.Fatalf("%s size %d: %v", dir.name, size, err)
			}
			if !bytes.Equal(got.Consume(), payload) {
				t.Fatalf("%s size %d: payload mismatch", dir.name, size)
			}
		}
	}
}
