// Package library exposes regular media files directly inside one trusted root.
package library

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"
)

var ErrFile = errors.New("not a library media file")

func Valid(name string) bool {
	if name == "" || len(name) > 255 || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".mov", ".m4v", ".mkv", ".webm", ".ts", ".avi", ".mpg", ".mp3", ".m4a", ".wav", ".flac", ".ogg", ".aac":
		return true
	}
	return false
}

func Check(root *os.Root, name string) error {
	if root == nil || !Valid(name) {
		return ErrFile
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return ErrFile
	}
	return nil
}

func List(root *os.Root) ([]string, error) {
	files := []string{}
	if root == nil {
		return files, nil
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, errors.New("cannot list library")
	}
	for _, x := range entries {
		if x.Type().IsRegular() && Valid(x.Name()) {
			files = append(files, x.Name())
		}
	}
	return files, nil
}

// Open relative to the retained directory FD at use time and inspect that FD,
// not a previously validated pathname. FFmpeg only sees the private copy.
func Stage(ctx context.Context, root *os.Root, name, dir string) (string, error) {
	if root == nil || !Valid(name) {
		return "", ErrFile
	}
	// Use openat directly: os.Root normally resolves even in-root symlinks.
	parent, err := root.Open(".")
	if err != nil {
		return "", ErrFile
	}
	defer parent.Close()
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", ErrFile
	}
	src := os.NewFile(uintptr(fd), name)
	defer src.Close()
	st, err := src.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", ErrFile
	}
	dst := filepath.Join(dir, "input"+filepath.Ext(name))
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", errors.New("cannot stage library file")
	}
	buf := make([]byte, 128*1024)
	_, err = io.CopyBuffer(out, contextReader{ctx, src}, buf)
	ce := out.Close()
	if err != nil || ce != nil {
		return "", errors.New("library file copy failed")
	}
	return dst, nil
}

type contextReader struct {
	context.Context
	r io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}
