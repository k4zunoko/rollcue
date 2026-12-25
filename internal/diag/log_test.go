package diag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateAndDrain(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "diagnostics.jsonl")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, limit); err != nil {
		t.Fatal(err)
	}
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(WithTrack(t.Context(), 7, true))
	end := l.Start(ctx, 0, "normalize")
	cancel()
	end(errors.New("secret details"))
	l.Close()
	if st, err := os.Stat(path + ".1"); err != nil || st.Size() != limit {
		t.Fatal("rotation", err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("permissions", err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "secret") {
		t.Fatal("unexpected log", err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatal(lines)
	}
	for i, event := range []string{"normalize_start", "normalize_end"} {
		var e Event
		if err := json.Unmarshal([]byte(lines[i]), &e); err != nil || e.Event != event || e.Time.IsZero() || !e.Ahead || e.ID != 7 || i == 1 && e.Result != "canceled" {
			t.Fatal(lines[i], err)
		}
	}
}

func TestRejectLink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "state.json"), filepath.Join(dir, "diagnostics.jsonl")); err != nil {
		t.Fatal(err)
	}
	if l, err := Open(dir); err == nil {
		l.Close()
		t.Fatal("accepted symlink")
	}
}
