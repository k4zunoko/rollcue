// Package engine serializes commands and worker completions in one event loop.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/k4zunoko/rollcue/internal/diag"
)

type Source struct{ Kind, Value string }
type Item struct {
	ID       int     `json:"id"`
	Title    string  `json:"title"`
	Stage    string  `json:"stage"`
	Duration float64 `json:"duration_s,omitempty"`
}

type Asset struct {
	Path, Title string
	Duration    float64
	Release     func()
}

type Backend interface {
	Prepare(context.Context, Source) (*Asset, error)
	// Play is serialized with Close. A nil asset means black/silent keepalive.
	Play(context.Context, string, *Asset) error
	Close()
}

var ErrDisconnected = errors.New("receiver connection or authentication lost; queue stopped")

type Failure struct {
	Time   time.Time `json:"time"`
	Title  string    `json:"title"`
	Reason string    `json:"reason"`
}

type Saved struct {
	Locked   bool      `json:"locked"`
	Failures []Failure `json:"recent_failures,omitempty"`
}

type Snapshot struct {
	Saved
	State      string  `json:"state"`
	Mode       string  `json:"mode"`
	Dry        bool    `json:"dry_run"`
	Prefetch   bool    `json:"prefetch"`
	Current    *Item   `json:"current"`
	Pending    []Item  `json:"pending"`
	Elapsed    float64 `json:"elapsed_s"`
	Sessions   int64   `json:"sessions"`
	SenderPID  int64   `json:"sender_pid,omitempty"`
	StoreError bool    `json:"store_error,omitempty"`
}

type Command struct {
	Op     string `json:"op"`
	Source string `json:"source,omitempty"`
	ID     int    `json:"id,omitempty"`
	To     int    `json:"to,omitempty"`
	Value  string `json:"value,omitempty"`
}

type request struct {
	cmd   Command
	src   Source
	reply chan response
}

type response struct {
	changed <-chan struct{}
	s       Snapshot
	err     error
}

type Engine struct {
	requests chan request
	done     chan struct{}
}

type Options struct {
	NoPrefetch  bool
	File        string
	Dry         bool
	Idle, Retry time.Duration
	Mode        string
}

type entry struct {
	Item
	source Source
	asset  *Asset
	tries  int
}

type job struct {
	t        *entry
	cancel   context.CancelFunc
	canceled bool
	kind     string
}

func (j *job) stop() {
	if j != nil && !j.canceled {
		j.canceled = true
		j.cancel()
	}
}

type event struct {
	j   *job
	a   *Asset
	err error
}

type loop struct {
	Backend
	Options
	Saved
	q                           []*entry
	next                        int
	mode                        string
	prep, out                   *job
	active, closing, storeError bool
	started, retryAt, idleAt    time.Time
	changed                     chan struct{}
	events                      chan event
}

func New(ctx context.Context, b Backend, o Options) (*Engine, error) {
	l := &loop{Backend: b, Options: o, mode: o.Mode, changed: make(chan struct{}), events: make(chan event, 2)}
	if l.mode == "" {
		l.Mode = "stream"
		l.mode = l.Mode
	}
	if o.Retry <= 0 {
		l.Retry = 2 * time.Second
	}
	data, err := os.ReadFile(o.File)
	if err == nil {
		if err = json.Unmarshal(data, &l.Saved); err != nil {
			return nil, fmt.Errorf("invalid state: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	e := &Engine{make(chan request), make(chan struct{})}
	go l.run(ctx, e)
	return e, nil
}

func (e *Engine) Done() <-chan struct{} { return e.done }
func (e *Engine) Do(ctx context.Context, c Command, src Source) (Snapshot, error) {
	a, err := e.query(ctx, c, src)
	return a.s, err
}

// Observe returns the current snapshot and a broadcast that closes on mutation.
func (e *Engine) Observe(ctx context.Context) (Snapshot, <-chan struct{}, error) {
	a, err := e.query(ctx, Command{Op: "status"}, Source{})
	return a.s, a.changed, err
}

func (e *Engine) query(ctx context.Context, c Command, src Source) (response, error) {
	r := request{c, src, make(chan response, 1)}
	select {
	case e.requests <- r:
	case <-ctx.Done():
		return response{}, ctx.Err()
	case <-e.done:
		return response{}, errors.New("daemon stopped")
	}
	select {
	case a := <-r.reply:
		return a, a.err
	case <-ctx.Done():
		return response{}, ctx.Err()
	}
}

func (l *loop) save() error {
	b, err := json.Marshal(l.Saved)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(l.File), "state-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	if err = os.Rename(f.Name(), l.File); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(l.File))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (l *loop) fail(t *entry, err error) {
	title := "Output"
	if t != nil {
		title = t.Title
	}
	l.Failures = append([]Failure{{time.Now(), title, err.Error()}}, l.Failures...)
	if len(l.Failures) > 12 {
		l.Failures = l.Failures[:12]
	}
	l.storeError = l.save() != nil
}

func (l *loop) head() *entry {
	if len(l.q) == 0 {
		return nil
	}
	return l.q[0]
}

func (l *loop) release(t *entry) {
	if t == nil || l.out != nil && l.out.t == t {
		return
	}
	for _, x := range l.q {
		if x == t {
			return
		}
	}
	if t.asset != nil && t.asset.Release != nil {
		t.asset.Release()
		t.asset = nil
	}
}

func (l *loop) drop(i int) {
	t := l.q[i]
	l.q = slices.Delete(l.q, i, i+1)
	if l.prep != nil && l.prep.t == t {
		l.prep.stop()
	}
	if l.out != nil && l.out.t == t {
		l.out.stop()
	}
	if i == 0 {
		l.retryAt = time.Time{}
	}
	l.release(t)
}

func (l *loop) stop() {
	for len(l.q) > 0 {
		l.drop(len(l.q) - 1)
	}
	l.out.stop()
	l.closing = true
}

func (l *loop) apply(c Command, src Source) error {
	switch c.Op {
	case "status":
	case "play", "add":
		if l.Locked {
			return errors.New("output locked")
		}
		if src.Value == "" {
			return errors.New("missing source")
		}
		if c.Op == "play" {
			for len(l.q) > 0 {
				l.drop(0)
			}
		}
		if len(l.q) >= 30 {
			return errors.New("queue is full")
		}
		l.next++
		title := filepath.Base(src.Value)
		if src.Kind == "youtube" {
			title = "YouTube"
		}
		l.q = append(l.q, &entry{Item: Item{ID: l.next, Title: title, Stage: "queued"}, source: src})
	case "skip":
		if len(l.q) > 0 {
			l.drop(0)
		}
	case "stop":
		l.stop()
	case "clear":
		for len(l.q) > 1 {
			l.drop(len(l.q) - 1)
		}
	case "rm", "move":
		i := 1
		for ; i < len(l.q) && l.q[i].ID != c.ID; i++ {
		}
		if i >= len(l.q) {
			return errors.New("pending item not found")
		}
		if c.Op == "rm" {
			l.drop(i)
		} else {
			if c.To < 1 || c.To >= len(l.q) {
				return errors.New("destination outside pending queue")
			}
			t := l.q[i]
			l.q = slices.Delete(l.q, i, i+1)
			l.q = append(l.q, nil)
			copy(l.q[c.To+1:], l.q[c.To:])
			l.q[c.To] = t
		}
	case "mode":
		if c.Value != "per-track" && c.Value != "stream" {
			return errors.New("use mode stream|per-track")
		}
		l.Mode = c.Value
		if l.mode != c.Value {
			l.mode = c.Value
			l.closing = true
			l.out.stop()
			l.retryAt = time.Time{}
			if t := l.head(); t != nil && t.asset != nil {
				t.Stage = "ready"
				t.tries = 0
			}
		}
	case "lock":
		if c.Value != "on" && c.Value != "off" {
			return errors.New("use lock on|off")
		}
		old := l.Locked
		l.Locked = c.Value == "on"
		if l.Locked {
			l.stop()
		}
		if err := l.save(); err != nil {
			if !l.Locked {
				l.Locked = old
			}
			l.storeError = true
			return errors.New("cannot persist output lock")
		}
		l.storeError = false
	default:
		return errors.New("unknown command")
	}
	return nil
}

func (l *loop) start(ctx context.Context, kind string, t *entry) *job {
	ctx, cancel := context.WithCancel(ctx)
	j := &job{t: t, cancel: cancel, kind: kind}
	mode := l.mode
	var a *Asset
	if t != nil {
		a = t.asset
		ctx = diag.WithTrack(ctx, t.ID, t != l.head())
	}
	go func() {
		ev := event{j: j}
		switch kind {
		case "prep":
			ev.a, ev.err = l.Prepare(ctx, t.source)
		case "close":
			l.Close()
		default:
			ev.err = l.Play(ctx, mode, a)
		}
		l.events <- ev
	}()
	return j
}

func (l *loop) tick(ctx context.Context) {
	now := time.Now()
	head := l.head()
	if head != nil {
		l.idleAt = time.Time{}
	} else if l.active && l.idleAt.IsZero() {
		l.idleAt = now.Add(l.Idle)
	}
	// Use the same window for eviction and dispatch after reordering.
	window := 2
	if l.NoPrefetch {
		window = 1
	}
	for i, t := range l.q {
		if i < window {
			continue
		}
		if l.prep != nil && l.prep.t == t {
			l.prep.stop()
		}
		if t.asset != nil {
			if t.asset.Release != nil {
				t.asset.Release()
			}
			t.asset = nil
			t.Stage = "queued"
		}
	}
	// On skip/replace the new head may already be visible while Play is
	// still unwinding. Don't overlap it with preparation in serial mode.
	playing := l.out != nil && l.out.kind == "play"
	if l.prep == nil && !(l.NoPrefetch && playing) {
		for i, t := range l.q {
			if i == window {
				break
			}
			if t.asset == nil {
				t.Stage = "preparing"
				l.prep = l.start(ctx, "prep", t)
				break
			}
		}
	}
	if head == nil && l.active && !now.Before(l.idleAt) {
		l.closing = true
	}
	if l.closing {
		if l.out != nil {
			if l.out.kind != "close" {
				l.out.stop()
			}
			return
		}
		if l.active {
			l.out = l.start(ctx, "close", nil)
			return
		}
		l.closing = false
	}
	if head == nil && !l.active {
		l.mode = l.Mode
		l.idleAt = time.Time{}
	}
	ready := head != nil && head.asset != nil && !now.Before(l.retryAt)
	if l.out != nil {
		if l.out.kind == "fill" && ready {
			l.out.stop()
		}
		return
	}
	if ready {
		l.active = true
		head.Stage = "playing"
		l.started = now
		l.out = l.start(ctx, "play", head)
	} else if l.active {
		l.out = l.start(ctx, "fill", nil)
	}
}

func (l *loop) finish(ev event) {
	j := ev.j
	j.cancel()
	t := j.t
	if j.kind == "prep" {
		l.prep = nil
		if !j.canceled && ev.err == nil {
			t.asset = ev.a
			t.Duration = ev.a.Duration
			t.Stage = "ready"
			if ev.a.Title != "" {
				t.Title = ev.a.Title
			}
			return
		}
		if ev.a != nil && ev.a.Release != nil {
			ev.a.Release()
		}
		t.Stage = "queued"
		if !j.canceled {
			l.fail(t, ev.err)
			for i, x := range l.q {
				if x == t {
					l.drop(i)
					break
				}
			}
		}
		return
	}
	l.out = nil
	if j.kind == "close" {
		l.active = false
		l.closing = false
		l.idleAt = time.Time{}
		return
	}
	defer l.release(t)
	if errors.Is(ev.err, ErrDisconnected) {
		l.fail(t, ErrDisconnected)
		l.stop()
		return
	}
	if j.canceled {
		if l.mode == "per-track" {
			l.closing = true
		}
		return
	}
	if ev.err == nil {
		if t != nil && l.head() == t {
			l.drop(0)
		}
		if l.mode == "per-track" {
			l.closing = true
			l.retryAt = time.Now().Add(l.Retry)
		}
		return
	}
	l.fail(t, ev.err)
	l.closing = true
	if t != nil {
		t.tries++
		t.Stage = "backoff"
		l.retryAt = time.Now().Add(l.Retry * time.Duration(t.tries))
		if t.tries >= 3 {
			if l.mode == "stream" {
				l.mode = "per-track"
				t.tries = 0
			} else {
				l.drop(0)
			}
		}
	}
}

func (l *loop) snap() Snapshot {
	s := Snapshot{Saved: l.Saved, Dry: l.Dry, Prefetch: !l.NoPrefetch, Mode: l.mode, State: "idle", Pending: []Item{}, StoreError: l.storeError}
	if b, ok := l.Backend.(interface{ Stats() (int64, int64) }); ok {
		s.Sessions, s.SenderPID = b.Stats()
	}
	if l.Locked {
		s.State = "locked"
	}
	if l.closing {
		s.State = "stopping"
	}
	for i, t := range l.q {
		if i == 0 {
			x := t.Item
			s.Current = &x
			s.State = x.Stage
			if x.Stage == "playing" {
				s.Elapsed = time.Since(l.started).Seconds()
			}
		} else {
			s.Pending = append(s.Pending, t.Item)
		}
	}
	if s.Current == nil && l.out != nil && l.out.kind == "fill" && !l.closing {
		s.State = "keepalive"
	}
	return s
}

func (l *loop) run(ctx context.Context, e *Engine) {
	defer close(e.done)
	timer := time.NewTicker(100 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			l.stop()
			for l.prep != nil || l.out != nil {
				l.finish(<-l.events)
			}
			l.Close()
			return
		case r := <-e.requests:
			err := l.apply(r.cmd, r.src)
			l.tick(ctx)
			if r.cmd.Op != "status" {
				l.notify()
			}
			r.reply <- response{s: l.snap(), err: err, changed: l.changed}
		case ev := <-l.events:
			l.finish(ev)
			l.tick(ctx)
			l.notify()
		case <-timer.C:
			l.tick(ctx)
		}
	}
}

func (l *loop) notify() { close(l.changed); l.changed = make(chan struct{}) }
