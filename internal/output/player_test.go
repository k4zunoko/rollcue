package output

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/k4zunoko/rollcue/internal/config"
	"github.com/k4zunoko/rollcue/internal/diag"
	"github.com/k4zunoko/rollcue/internal/engine"
	"github.com/k4zunoko/rollcue/internal/media"
)

func fakePlayer(t *testing.T, body string) *Player {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "mock")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "pair.json")
	content := []byte(`{"test":{"pairing_id":"dummy","ed25519_seed":"dummy","ed25519_public":"dummy","receiver_ed25519_public":"dummy"},"other":{}}`)
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := New(config.Config{Target: "127.0.0.1", DeviceID: "test", Doubletake: script, Credentials: path}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.Dispose()
		b, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(b, content) {
			t.Fatal("source pairing store changed")
		}
	})
	return p
}

func TestFakeSenderContract(t *testing.T) {
	t.Setenv("DOUBLETAKE_CODE", "dummy")
	p := fakePlayer(t, `test "$1 $2 $3 $4 $5 $6 $7 $8 $9 ${10}" = '-target 127.0.0.1 -device-id test -timing ntp -creds /proc/self/fd/3 -video-source /test.mp4'
test -z "${DOUBLETAKE_CODE:-}"
grep -q dummy "$8"
! grep -q other "$8" || exit 1
if echo changed > "$8"; then exit 1; fi
`)
	if err := p.Play(t.Context(), "per-track", &engine.Asset{Path: "/test.mp4"}); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineStopsSender(t *testing.T) {
	p := fakePlayer(t, "echo 'connection refused' >&2\nsleep 30\n")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.Play(ctx, "stream", &engine.Asset{Path: "/not-used"}); !errors.Is(err, engine.ErrDisconnected) {
		t.Fatal(err)
	}
}

func TestPacedStreamKeepsReceiverAndPTS(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("requires FFmpeg")
		}
	}
	d := t.TempDir()
	path := filepath.Join(d, "clip.mp4")
	c := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s=64x64:r=30", "-t", "1.2", path)
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	prep := media.Preparer{Work: d, Software: true}
	a, err := prep.Prepare(t.Context(), engine.Source{Kind: "file", Value: path})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	capture := filepath.Join(d, "capture.ts")
	t.Setenv("ROLLCUE_CAPTURE", capture)
	p := fakePlayer(t, "exec cat > \"$ROLLCUE_CAPTURE\"\n")
	p.Log, err = diag.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Play(t.Context(), "stream", a); err != nil {
		t.Fatal(err)
	}
	pid := p.pid.Load()
	for _, track := range []*engine.Asset{nil, a} {
		before := p.high
		ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
		err := p.Play(ctx, "stream", track)
		cancel()
		if err == nil || p.high <= before {
			t.Fatal("expected paced TS before cancellation", err, before, p.high)
		}
	}
	if err := p.Play(t.Context(), "stream", a); err != nil {
		t.Fatal(err)
	}
	if n, pid2 := p.Stats(); n != 1 || pid == 0 || pid2 != pid {
		t.Fatalf("receiver changed: %d %d %d", n, pid, pid2)
	}
	p.Close()
	p.Log.Close()
	var samples, fills int
	for _, e := range events(t, d) {
		if e.Event == "pace" && e.Audio != nil && e.Video != nil && e.TSKbps > 0 {
			samples++
		}
		if e.Event == "fill_end" && e.Result == "canceled" {
			fills++
		}
	}
	if samples < 2 || fills != 1 {
		t.Fatal(samples, fills)
	}
	b, err := os.ReadFile(capture)
	if err != nil || len(b) == 0 || len(b)%188 != 0 {
		t.Fatal("incomplete stream", err)
	}
	for i := 0; i < len(b); i += 188 {
		if b[i] != 0x47 {
			t.Fatal("sync")
		}
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "packet=stream_index,pts", "-of", "json", capture).Output()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Packets []struct {
			Stream int `json:"stream_index"`
			PTS    int64
		}
	}
	if err = json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	last := map[int]int64{}
	for _, p := range doc.Packets {
		if prev, ok := last[p.Stream]; ok && (p.PTS <= prev || p.PTS-prev > 90000) {
			t.Fatalf("PTS gap %d -> %d", prev, p.PTS)
		}
		last[p.Stream] = p.PTS
	}
	if len(last) != 2 || last[0] < 2*90000 {
		t.Fatal(last)
	}
}
