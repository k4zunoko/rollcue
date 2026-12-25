package output

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/k4zunoko/rollcue/internal/diag"
	"github.com/k4zunoko/rollcue/internal/engine"
)

func events(t *testing.T, dir string) []diag.Event {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "diagnostics.jsonl"))
	if err != nil || bytes.Contains(b, []byte("SECRET")) {
		t.Fatal("invalid or sensitive log", err)
	}
	var events []diag.Event
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte{'\n'}) {
		var e diag.Event
		if err := json.Unmarshal(line, &e); err != nil || e.Time.IsZero() || e.Session != 1 {
			t.Fatalf("%s: %v", line, err)
		}
		events = append(events, e)
	}
	return events
}

func TestFragmentedRates(t *testing.T) {
	d := t.TempDir()
	l, err := diag.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	r := receiver{log: l, session: 1, offline: make(chan struct{})}
	s := "SECRET [CAPTURE] auto bitrate selected: 4147 kbps for 1920x1080@30fps\n" +
		"[CAPTURE] auto bitrate selected: 123456789 kbps\n" +
		strings.Repeat("x", 4096) + "[CAPTURE] auto bitrate selected: 123 kbps\n" +
		"SECRET connection reset\n[CAPTURE] network controller changed video bitrate from 4147 to 2196 kbps\r\n"
	for i := range len(s) {
		r.Write([]byte{s[i]})
	}
	l.Close()
	select {
	case <-r.offline:
	default:
		t.Fatal("missed disconnect")
	}
	got := events(t, d)
	if len(got) != 2 || got[0].Target != 4147 || got[1].Previous != 4147 || got[1].Target != 2196 {
		t.Fatal(got)
	}
}

func TestSenderLifecycleLog(t *testing.T) {
	d := t.TempDir()
	l, err := diag.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	p := fakePlayer(t, `printf 'SECRET token\n[CAPTURE] auto bitrate selected: 4147 kbps' >&2`)
	p.Log = l
	err = p.Play(diag.WithTrack(t.Context(), 2, false), "per-track", &engine.Asset{Path: "/SECRET.mp4"})
	p.Close()
	l.Close()
	if err != nil {
		t.Fatal(err)
	}
	got := events(t, d)
	if len(got) != 5 || got[0].Event != "session_start" || got[4].Event != "session_end" || got[3].Event != "track_end" || got[3].Result != "ok" {
		t.Fatal(got)
	}
	if got[1].Event == "bitrate" {
		got[1], got[2] = got[2], got[1]
	}
	if got[1].Event != "track_start" || got[1].ID != 2 || got[2].Target != 4147 {
		t.Fatal(got)
	}
}

func TestPaceStall(t *testing.T) {
	start := time.Now()
	m := meter{window: start, last: start.Add(700 * time.Millisecond), writing: start.Add(900 * time.Millisecond), bytes: 125000}
	m.video.observe(start, 90000)
	m.video.observe(m.last, 90000+63000)
	m.audio.observe(start, 180000)
	m.audio.observe(m.last, 180000+54000)
	p := m.sample(start.Add(time.Second))
	if p.Video.PTS != 1700 || p.Video.Lag != 300 || p.Audio.Lag != 400 || p.TSKbps != 1000 || p.MaxGapMS != 300 || p.MaxWriteMS != 100 {
		t.Fatal(p)
	}
	p = m.sample(start.Add(2 * time.Second))
	if p.TSKbps != 0 || p.MaxGapMS != 1300 || p.MaxWriteMS != 1100 || p.Audio.Lag != 1400 {
		t.Fatal(p)
	}
}
