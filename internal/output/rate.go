package output

import (
	"bytes"
	"regexp"
	"strconv"

	"github.com/k4zunoko/rollcue/internal/diag"
)

// Doubletake logs the encoder target, not measured network throughput.
var rateLine = regexp.MustCompile(`\[CAPTURE\] (?:auto bitrate selected: |network controller changed video bitrate from ([0-9]{1,7}) to )([0-9]{1,7}) kbps(?: |$)`)

// Writes can split lines anywhere. Discard oversized lines rather than
// buffering arbitrary stderr or blocking disconnection detection.
func (r *receiver) rates(b []byte) {
	const maxLine = 1024
	for len(b) > 0 {
		part, rest, complete := bytes.Cut(b, []byte{'\n'})
		b = rest
		if len(r.line)+len(part) > maxLine {
			r.skipLine = true
		}
		if !r.skipLine {
			r.line = append(r.line, part...)
		}
		if complete {
			r.finishLine()
		}
	}
}

func (r *receiver) finishLine() {
	if !r.skipLine {
		if m := rateLine.FindSubmatch(bytes.TrimSpace(r.line)); m != nil {
			previous, _ := strconv.Atoi(string(m[1]))
			target, _ := strconv.Atoi(string(m[2]))
			r.log.Record(diag.Event{Event: "bitrate", Session: r.session, Previous: previous, Target: target})
		}
	}
	r.skipLine = false
	r.line = r.line[:0]
}
