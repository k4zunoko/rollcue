// Package proc starts cancellable Linux process groups, never shell commands.
package proc

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	c.Cancel = func() error {
		err := syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	c.WaitDelay = time.Second
	c.Env = []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "DOUBLETAKE_") {
			c.Env = append(c.Env, v)
		}
	}
	return c
}

type Limited struct {
	B        []byte
	Max      int
	Overflow bool
}

func (w *Limited) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > w.Max-len(w.B) {
		p = p[:w.Max-len(w.B)]
		w.Overflow = true
	}
	w.B = append(w.B, p...)
	return n, nil
}

func Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	w := Limited{Max: 1 << 20}
	c := Command(ctx, name, args...)
	c.Stdout = &w
	c.Stderr = io.Discard
	if err := c.Run(); err != nil {
		return nil, errors.New(name + " failed: " + err.Error())
	}
	if w.Overflow {
		return nil, errors.New(name + " output too large")
	}
	return w.B, nil
}
