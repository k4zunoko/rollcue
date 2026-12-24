package library

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStageUsesCheckedRegularFile(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.WriteFile("clip.mp4", []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = Check(root, "clip.mp4"); err != nil {
		t.Fatal(err)
	}
	p, err := Stage(t.Context(), root, "clip.mp4", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "video" {
		t.Fatal(string(b), err)
	}
	for _, name := range []string{"../clip.mp4", "/x/clip.mp4", ".hidden.mp4", "notes.txt"} {
		if Check(root, name) == nil {
			t.Fatal(name)
		}
	}
	if err = root.Remove("clip.mp4"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(t.TempDir(), "other.mp4"), filepath.Join(dir, "clip.mp4")); err != nil {
		t.Fatal(err)
	}
	if _, err = Stage(t.Context(), root, "clip.mp4", t.TempDir()); err == nil {
		t.Fatal("replaced file accepted")
	}
	if err = root.Remove("clip.mp4"); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile("notes.txt", []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = root.Symlink("notes.txt", "clip.mp4"); err != nil {
		t.Fatal(err)
	}
	if _, err = Stage(t.Context(), root, "clip.mp4", t.TempDir()); err == nil {
		t.Fatal("in-root symlink accepted")
	}
	if files, err := List(root); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
