package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/k4zunoko/rollcue/internal/diag"
	"github.com/k4zunoko/rollcue/internal/engine"
)

func TestDownloadUsesBoundedFallback(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	marker := filepath.Join(d, "calls")
	t.Setenv("CALLS", marker)
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$CALLS"
if [ "$(wc -l < "$CALLS")" = 1 ]; then echo 'HTTP Error 403' >&2; exit 1; fi
while [ "$1" != '-o' ]; do shift; done
file=${2%.\%\(ext\)s}.mp4
touch "$file"
echo 'sample title'
`
	if err := os.WriteFile(filepath.Join(d, "yt-dlp"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Preparer{Node: "/opt/node"}
	path, title, err := p.download(t.Context(), "https://www.youtube.com/watch?v=abcdefghijk", d)
	if err != nil || path == "" || title != "sample title" {
		t.Fatal(path, title, err)
	}
	b, _ := os.ReadFile(marker)
	s := string(b)
	if strings.Count(s, "--limit-rate 4M") != 2 || !strings.Contains(s, "--js-runtimes node:/opt/node") || !strings.Contains(s, "b[height<=720]/b") {
		t.Fatal(s)
	}
}

func TestPrefetchLogExcludesDownloadDetails(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PATH", d)
	script := "#!/bin/sh\necho 'SECRET title'\necho 'SECRET token' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(d, "yt-dlp"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	l, err := diag.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	p := Preparer{Work: d, Log: l, Live: true}
	_, err = p.Prepare(diag.WithTrack(t.Context(), 3, true), engine.Source{Kind: "youtube", Value: "https://example.invalid/SECRET"})
	l.Close()
	if err == nil {
		t.Fatal("expected download failure")
	}
	b, err := os.ReadFile(filepath.Join(d, "diagnostics.jsonl"))
	if err != nil || strings.Contains(string(b), "SECRET") {
		t.Fatal("invalid log", err)
	}
	s := string(b)
	if strings.Count(s, `"track":3,"ahead":true`) != 2 || !strings.Contains(s, "download_start") || !strings.Contains(s, "download_end") || !strings.Contains(s, `"result":"error"`) {
		t.Fatal(s)
	}
}
