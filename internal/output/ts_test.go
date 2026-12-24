package output

import (
	"bytes"
	"testing"
)

// A minimal PES header (no adaptation field); use fragmented writes like an OS pipe.
func tsPacket(v int64) []byte {
	b := make([]byte, packet)
	b[0], b[1], b[3] = 0x47, 0x40, 0x10
	b[6], b[7], b[11], b[12] = 1, 0xe0, 0x80, 5
	q := b[13:]
	q[0] = 0x21 | byte(v>>29&14)
	q[1] = byte(v >> 22)
	q[2] = 1 | byte(v>>14&0xfe)
	q[3] = byte(v >> 7)
	q[4] = 1 | byte(v<<1)
	return b
}
func TestRelayFragmentAndPTSWrap(t *testing.T) {
	const wrap = 1 << 33
	data := append(tsPacket(wrap-2), tsPacket(5)...)
	var dst bytes.Buffer
	high := int64(-1)
	r := relay{dst: &dst, high: &high}
	for _, b := range data {
		if _, err := r.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(dst.Bytes(), data) || high != wrap+5 {
		t.Fatal("fragmented relay", high)
	}
	if _, err := r.Write(make([]byte, packet)); err == nil {
		t.Fatal("expected TS sync error")
	}
}
