package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type fake struct{ fail bool }

func (fake) Prepare(ctx context.Context, s Source) (*Asset, error) {
	return &Asset{Path: s.Value, Duration: 1}, nil
}

func (f fake) Play(ctx context.Context, mode string, a *Asset) error {
	if f.fail && mode == "stream" {
		return errors.New("failed")
	}
	<-ctx.Done()
	return ctx.Err()
}

func (fake) Close() {}
func start(t *testing.T, b Backend, p string) *Engine {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e, err := New(ctx, b, Options{File: p, Retry: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); <-e.Done() })
	return e
}

func cmd(t *testing.T, e *Engine, c Command) Snapshot {
	t.Helper()
	s, err := e.Do(context.Background(), c, Source{"file", "/clip"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func until(t *testing.T, e *Engine, ok func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		s := cmd(t, e, Command{Op: "status"})
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %+v", s)
		}
		time.Sleep(time.Millisecond * 10)
	}
}

func TestPrefetchSkipLockAndColdStart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	e := start(t, fake{}, p)
	for range 3 {
		cmd(t, e, Command{Op: "add"})
	}
	until(t, e, func(s Snapshot) bool {
		return s.Prefetch && s.State == "playing" && s.Pending[0].Stage == "ready" && s.Pending[1].Stage == "queued"
	})
	cmd(t, e, Command{Op: "move", ID: 3, To: 1})
	cmd(t, e, Command{Op: "skip"})
	until(t, e, func(s Snapshot) bool { return s.State == "playing" && s.Current.ID == 3 })
	cmd(t, e, Command{Op: "lock", Value: "on"})
	until(t, e, func(s Snapshot) bool { return s.State == "locked" && s.Current == nil })
	e2 := start(t, fake{}, p)
	if s := cmd(t, e2, Command{Op: "status"}); !s.Locked || s.Current != nil {
		t.Fatal(s)
	}
	if _, err := e2.Do(context.Background(), Command{Op: "add"}, Source{"file", "x"}); err == nil {
		t.Fatal("locked add")
	}
}

func TestBoundedRetryAndRecovery(t *testing.T) {
	e := start(t, fake{true}, filepath.Join(t.TempDir(), "state.json"))
	cmd(t, e, Command{Op: "add"})
	s := until(t, e, func(s Snapshot) bool { return s.Mode == "per-track" && s.State == "playing" })
	if len(s.Failures) != 3 {
		t.Fatal(s)
	}
	cmd(t, e, Command{Op: "stop"})
	until(t, e, func(s Snapshot) bool { return s.Mode == "stream" && s.State == "idle" })
}

type disconnected struct{ fake }

func (disconnected) Play(ctx context.Context, mode string, a *Asset) error { return ErrDisconnected }
func TestDisconnectClearsQueueWithoutRetry(t *testing.T) {
	e := start(t, disconnected{}, filepath.Join(t.TempDir(), "state.json"))
	cmd(t, e, Command{Op: "play"})
	s := until(t, e, func(s Snapshot) bool { return s.State == "idle" && len(s.Failures) > 0 })
	if s.Current != nil || len(s.Failures) != 1 {
		t.Fatal(s)
	}
}

type alwaysFail struct{ fake }

func (alwaysFail) Play(context.Context, string, *Asset) error { return errors.New("sender failed") }
func TestRetryExhaustionSkipsAndRestoresMode(t *testing.T) {
	e := start(t, alwaysFail{}, filepath.Join(t.TempDir(), "state.json"))
	cmd(t, e, Command{Op: "add"})
	s := until(t, e, func(s Snapshot) bool { return s.Current == nil && s.State == "idle" && s.Mode == "stream" })
	if len(s.Failures) != 6 {
		t.Fatalf("got %d failures, want 3 stream + 3 per-track", len(s.Failures))
	}
}

type blockedPrep struct {
	fake
	started, release chan struct{}
}

func (b blockedPrep) Prepare(ctx context.Context, s Source) (*Asset, error) {
	if s.Value == "slow" {
		close(b.started)
		<-ctx.Done()
		return &Asset{Release: func() { close(b.release) }}, nil
	}
	return b.fake.Prepare(ctx, s)
}
func TestLatePreparedAssetReleasedAfterReplace(t *testing.T) {
	b := blockedPrep{started: make(chan struct{}), release: make(chan struct{})}
	e := start(t, b, filepath.Join(t.TempDir(), "state.json"))
	if _, err := e.Do(t.Context(), Command{Op: "add"}, Source{"file", "slow"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.started:
	case <-time.After(time.Second):
		t.Fatal("prepare did not start")
	}
	cmd(t, e, Command{Op: "play"})
	until(t, e, func(s Snapshot) bool { return s.State == "playing" && s.Current.ID == 2 })
	select {
	case <-b.release:
	default:
		t.Fatal("stale asset not released")
	}
}

type serialBackend struct {
	fake
	finish   chan struct{}
	stopping chan struct{}
}

func (b serialBackend) Play(ctx context.Context, mode string, a *Asset) error {
	if a == nil {
		return b.fake.Play(ctx, mode, a)
	}
	select {
	case <-b.finish:
		return nil
	case <-ctx.Done():
		select {
		case b.stopping <- struct{}{}:
		default:
		}
		<-b.finish
		return ctx.Err()
	}
}

func TestNoPrefetchWaitsForNaturalEndAndSkip(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	b := serialBackend{finish: make(chan struct{}), stopping: make(chan struct{}, 1)}
	e, err := New(ctx, b, Options{File: filepath.Join(t.TempDir(), "state.json"), NoPrefetch: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); close(b.finish); <-e.Done() }()
	for range 3 {
		cmd(t, e, Command{Op: "add"})
	}
	check := func(id int) {
		t.Helper()
		s := until(t, e, func(s Snapshot) bool { return s.State == "playing" && s.Current.ID == id })
		if s.Prefetch {
			t.Fatal("expected prefetch off")
		}
		for _, item := range s.Pending {
			if item.Stage != "queued" {
				t.Fatal(item)
			}
		}
	}
	check(1)
	cmd(t, e, Command{Op: "move", ID: 3, To: 1})
	check(1)
	select {
	case b.finish <- struct{}{}:
	case <-time.After(time.Second):
		t.Fatal("play not started")
	}
	check(3)
	cmd(t, e, Command{Op: "skip"})
	select {
	case <-b.stopping:
	case <-time.After(time.Second):
		t.Fatal("play not canceled")
	}
	s := cmd(t, e, Command{Op: "status"})
	if s.Current.ID != 2 || s.State != "queued" {
		t.Fatal("preparation overlapped canceled Play", s)
	}
	b.finish <- struct{}{}
	check(2)
}
