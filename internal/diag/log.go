// Package diag records a small, fixed schema. Never pass through source names,
// process arguments, stderr, receiver details or error text.
package diag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

// Track is correlation metadata captured when the engine dispatches a job.
type Track struct {
	ID    int  `json:"track,omitempty"`
	Ahead bool `json:"ahead,omitempty"`
}

type trackKey struct{}

func WithTrack(ctx context.Context, id int, ahead bool) context.Context {
	return context.WithValue(ctx, trackKey{}, Track{id, ahead})
}

func TrackFrom(ctx context.Context) Track {
	t, _ := ctx.Value(trackKey{}).(Track)
	return t
}

type Event struct {
	Time  time.Time `json:"time"`
	Event string    `json:"event"`
	Track
	Prefetch *bool  `json:"prefetch,omitempty"`
	Session  int64  `json:"session,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Dry      bool   `json:"dry_run,omitempty"`
	Result   string `json:"result,omitempty"`
	Route    string `json:"route,omitempty"`
	Target   int    `json:"target_kbps,omitempty"`
	Previous int    `json:"previous_kbps,omitempty"`
	*Pace
	Dropped uint64 `json:"dropped,omitempty"`
}

type Pace struct {
	WindowMS   int64   `json:"window_ms"`
	TSKbps     int64   `json:"ts_kbps"`
	MaxGapMS   int64   `json:"max_gap_ms"`
	MaxWriteMS int64   `json:"max_write_ms"`
	Video      *Timing `json:"video,omitempty"`
	Audio      *Timing `json:"audio,omitempty"`
}

type Timing struct {
	PTS int64 `json:"pts_ms"`
	Lag int64 `json:"lag_ms"`
}

const limit = 4 << 20

// A single writer keeps disk I/O off the media and stderr pipes. Close after
// all producers have joined. A nil Log disables recording in standalone tests.
type Log struct {
	queue   chan Event
	done    chan struct{}
	dropped atomic.Uint64
}

func (l *Log) Record(e Event) {
	if l == nil {
		return
	}
	e.Time = time.Now()
	select {
	case l.queue <- e:
	default:
		l.dropped.Add(1)
	}
}

func (l *Log) Start(ctx context.Context, session int64, phase string) func(error) {
	e := Event{Track: TrackFrom(ctx), Session: session, Event: phase + "_start"}
	l.Record(e)
	return func(err error) {
		e.Event = phase + "_end"
		switch {
		case ctx.Err() != nil:
			e.Result = "canceled"
		case err != nil:
			e.Result = "error"
		default:
			e.Result = "ok"
		}
		l.Record(e)
	}
}

func openFile(path string) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		f.Close()
		return nil, 0, errors.New("need private diagnostics file")
	}
	return f, st.Size(), nil
}

// Open requires the daemon's locked private data directory.
func Open(dir string) (*Log, error) {
	path := filepath.Join(dir, "diagnostics.jsonl")
	f, size, err := openFile(path)
	if err != nil {
		return nil, err
	}
	l := &Log{queue: make(chan Event, 256), done: make(chan struct{})}
	go func() {
		defer close(l.done)
		if err := l.write(path, f, size); err != nil {
			fmt.Fprintln(os.Stderr, "rollcue: diagnostics write failed; recording stopped")
		}
	}()
	return l, nil
}

func (l *Log) write(path string, f *os.File, size int64) error {
	for e := range l.queue {
		e.Dropped = l.dropped.Swap(0)
		b, err := json.Marshal(e)
		if err != nil {
			f.Close()
			return err
		}
		b = append(b, '\n')
		if size+int64(len(b)) > limit {
			if err := f.Close(); err != nil {
				return err
			}
			if err := os.Rename(path, path+".1"); err != nil {
				return err
			}
			f, size, err = openFile(path)
			if err != nil {
				return err
			}
		}
		if _, err := f.Write(b); err != nil {
			f.Close()
			return err
		}
		size += int64(len(b))
	}
	return f.Close()
}

func (l *Log) Close() { close(l.queue); <-l.done }
