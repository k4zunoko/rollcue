package output

import (
	"errors"
	"io"
)

const packet = 188

// Relay only complete packets. Each write fits PIPE_BUF, so cancellation on a
// full Linux pipe cannot leave half a TS packet before the next pacer.
type relay struct {
	meter *meter
	dst   io.Writer
	high  *int64
	tail  []byte
}

func (r *relay) Write(p []byte) (int, error) {
	n := len(p)
	if len(r.tail) > 0 {
		p = append(r.tail, p...)
		r.tail = nil
	}
	for len(p) >= packet {
		size := min(len(p)/packet, 21) * packet
		b := p[:size]
		for i := 0; i < size; i += packet {
			if b[i] != 0x47 {
				return 0, errors.New("lost TS sync")
			}
		}
		if r.meter != nil {
			r.meter.begin()
		}
		w, err := r.dst.Write(b)
		if err != nil {
			return 0, err
		}
		if w != len(b) {
			return 0, io.ErrShortWrite
		}
		video, audio := int64(-1), int64(-1)
		for i := 0; i < size; i += packet {
			id, pts := observe(b[i:i+packet], r.high)
			switch {
			case id&0xf0 == 0xe0:
				video = pts
			case id&0xe0 == 0xc0:
				audio = pts
			}
		}
		if r.meter != nil {
			r.meter.sent(w, video, audio)
		}
		p = p[size:]
	}
	r.tail = append(r.tail[:0], p...)
	return n, nil
}

func observe(p []byte, high *int64) (byte, int64) {
	if p[1]&0x40 == 0 || p[3]&0x10 == 0 {
		return 0, 0
	}
	j := 4
	if p[3]&0x20 != 0 {
		j += int(p[4]) + 1
	}
	if j+14 > packet || p[j] != 0 || p[j+1] != 0 || p[j+2] != 1 || p[j+7]&0x80 == 0 {
		return 0, 0
	}
	q := p[j+9:]
	v := int64(q[0]&14)<<29 | int64(q[1])<<22 | int64(q[2]&0xfe)<<14 | int64(q[3])<<7 | int64(q[4]>>1)
	const wrap = 1 << 33
	if *high >= 0 {
		v += (*high / wrap) * wrap
		if v-*high > wrap/2 {
			v -= wrap
		} else if *high-v > wrap/2 {
			v += wrap
		}
	}
	if v > *high {
		*high = v
	}
	return p[j+3], v
}
