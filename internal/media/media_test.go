package media

import (
	"github.com/k4zunoko/rollcue/internal/engine"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAudioOnlyNormalizedAndReused(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("requires FFmpeg")
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.wav")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440", "-t", "0.6", path).CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	p := Preparer{Work: dir, Software: true}
	a, err := p.Prepare(t.Context(), engine.Source{Kind: "file", Value: path})
	if err != nil {
		t.Fatal(err)
	}
	if a.Duration < .55 || a.Duration > .7 {
		t.Fatal(a.Duration)
	}
	i, err := probe(t.Context(), a.Path)
	if err != nil {
		t.Fatal(err)
	}
	v, audio := i.streams()
	if !i.compatible(v, audio) {
		t.Fatalf("not normalized: %+v, %+v", v, audio)
	}
	b, err := p.Prepare(t.Context(), engine.Source{Kind: "file", Value: a.Path})
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != b.Path {
		t.Fatal("re-encoded compatible MP4")
	}
	b.Release()
	a.Release()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("input was removed")
	}
	if _, err := os.Stat(a.Path); !os.IsNotExist(err) {
		t.Fatal("staged asset was not removed")
	}
}
