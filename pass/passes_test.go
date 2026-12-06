package pass

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand"
	"testing"

	"github.com/bzEq/bxrx/core"
)

func generateRandomSlice(l int) []byte {
	m := l / 8
	r := l % 8
	var buf bytes.Buffer
	for i := 0; i < m; i++ {
		binary.Write(&buf, binary.BigEndian, rand.Uint64())
	}
	for i := 0; i < r; i++ {
		buf.WriteByte(byte(rand.Uint64()))
	}
	return buf.Bytes()
}

func testCodec(t *testing.T, enc core.Pass, dec core.Pass) {
	for i := 24; i < 24+8; i++ {
		v := &core.IoVec{}
		s := generateRandomSlice(i)
		ss := string(s)
		v.Take(s)
		if err := enc.Run(v); err != nil {
			t.Fatal(err)
		}
		if err := dec.Run(v); err != nil {
			t.Fatal(err)
		}
		sss := string(v.Consume())
		if ss != sss {
			t.Log(ss)
			t.Log(sss)
			t.Fatal("Slice not equal after enc and dec")
		}
	}
}

func TestTailPadding(t *testing.T) {
	enc := &TailPaddingEncoder{}
	dec := &TailPaddingDecoder{}
	testCodec(t, enc, dec)
}

func TestOBFS(t *testing.T) {
	enc := &OBFSEncoder{}
	dec := &OBFSDecoder{}
	testCodec(t, enc, dec)
}

func TestHTTP(t *testing.T) {
	buf := &bytes.Buffer{}
	enc := NewHTTPEncoder(buf)
	dec := NewHTTPDecoder(buf)
	testCodec(t, enc, dec)
}

type markerEncoder struct {
	mark byte
}

func (self *markerEncoder) Run(b *core.IoVec) error {
	b.Take([]byte{self.mark})
	return nil
}

type markerDecoder struct {
	mark byte
}

func (self *markerDecoder) Run(b *core.IoVec) error {
	t, err := b.LastByte()
	if err != nil {
		return core.Tr(err)
	}
	if t != self.mark {
		return core.Tr(fmt.Errorf("Unexpected marker %q, expected %q", t, self.mark))
	}
	return b.Drop(1)
}

func TestRandomCodecWithThreePMs(t *testing.T) {
	enc := &RandomEncoder{}
	dec := &RandomDecoder{}
	for i := 0; i < 3; i++ {
		mark := byte('a' + i)
		epm := &core.PassManager{}
		epm.AddPass(&markerEncoder{mark})
		enc.AddPM(epm)
		dpm := &core.PassManager{}
		dpm.AddPass(&markerDecoder{mark})
		dec.AddPM(dpm)
	}
	for i := 0; i < 100; i++ {
		testCodec(t, enc, dec)
	}
}

func TestRandomCodecWithoutPMs(t *testing.T) {
	enc := &RandomEncoder{}
	if err := enc.Run(core.FromSlice([]byte("x"))); err == nil {
		t.Fatal("RandomEncoder should reject empty pass manager list")
	}
	dec := &RandomDecoder{}
	if err := dec.Run(core.FromSlice([]byte("x"))); err == nil {
		t.Fatal("RandomDecoder should reject empty pass manager list")
	}
}

func TestRandomCodecWithTooManyPMs(t *testing.T) {
	enc := &RandomEncoder{}
	dec := &RandomDecoder{}
	for i := 0; i <= MAX_PASS_MANAGERS; i++ {
		enc.AddPM(&core.PassManager{})
		dec.AddPM(&core.PassManager{})
	}
	if err := enc.Run(core.FromSlice([]byte("x"))); err == nil {
		t.Fatal("RandomEncoder should reject too many pass managers")
	}
	if err := dec.Run(core.FromSlice([]byte("x"))); err == nil {
		t.Fatal("RandomDecoder should reject too many pass managers")
	}
}

func TestRandomCodec(t *testing.T) {
	enc := &RandomEncoder{}
	encPM0 := &core.PassManager{}
	encPM0.AddPass(&TailPaddingEncoder{})
	encPM0.AddPass(&OBFSEncoder{})
	enc.AddPM(encPM0)
	encPM1 := &core.PassManager{}
	encPM1.AddPass(&OBFSEncoder{})
	encPM1.AddPass(&TailPaddingEncoder{})
	enc.AddPM(encPM1)

	dec := &RandomDecoder{}
	decPM0 := &core.PassManager{}
	decPM0.AddPass(&OBFSDecoder{})
	decPM0.AddPass(&TailPaddingDecoder{})
	dec.AddPM(decPM0)
	decPM1 := &core.PassManager{}
	decPM1.AddPass(&TailPaddingDecoder{})
	decPM1.AddPass(&OBFSDecoder{})
	dec.AddPM(decPM1)
	testCodec(t, enc, dec)
}
