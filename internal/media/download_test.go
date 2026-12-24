package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
