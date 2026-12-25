package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/k4zunoko/rollcue/internal/config"
	"github.com/k4zunoko/rollcue/internal/diag"
	"github.com/k4zunoko/rollcue/internal/engine"
	"github.com/k4zunoko/rollcue/internal/media"
	"github.com/k4zunoko/rollcue/internal/output"
	"golang.org/x/sys/unix"
)

var videoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

func resolve(value string, dry bool) (engine.Source, error) {
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil || u.Scheme != "https" || u.User != nil {
			return engine.Source{}, errors.New("expected HTTPS YouTube video URL")
		}
		id := ""
		switch u.Host {
		case "youtu.be":
			id = strings.TrimPrefix(u.Path, "/")
		case "www.youtube.com", "youtube.com", "m.youtube.com", "music.youtube.com":
			if u.Path == "/watch" {
				id = u.Query().Get("v")
			} else {
				for _, p := range []string{"/shorts/", "/live/"} {
					if strings.HasPrefix(u.Path, p) {
						id = strings.TrimPrefix(u.Path, p)
					}
				}
			}
		}
		if !videoID.MatchString(id) {
			return engine.Source{}, errors.New("expected single YouTube video URL")
		}
		if dry {
			return engine.Source{}, errors.New("downloads disabled in dry-run")
		}
		return engine.Source{Kind: "youtube", Value: "https://www.youtube.com/watch?v=" + id}, nil
	}
	if !filepath.IsAbs(value) {
		return engine.Source{}, errors.New("expected absolute file path")
	}
	s, err := os.Stat(value)
	if err != nil || !s.Mode().IsRegular() {
		return engine.Source{}, errors.New("expected regular file")
	}
	return engine.Source{Kind: "file", Value: value}, nil
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

type resolver func(string) (engine.Source, error)

func api(e *engine.Engine, source resolver) *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/v1/events", events(e))
	m.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		s, err := e.Do(r.Context(), engine.Command{Op: "status"}, engine.Source{})
		if err != nil {
			http.Error(w, "shutting down", 503)
			return
		}
		reply(w, s)
	})
	m.HandleFunc("POST /api/v1/command", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "expected application/json", 415)
			return
		}
		var c engine.Command
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		d.DisallowUnknownFields()
		if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid command JSON", 400)
			return
		}
		var src engine.Source
		var err error
		if c.Op == "play" || c.Op == "add" {
			src, err = source(c.Source)
		}
		if err == nil {
			var s engine.Snapshot
			s, err = e.Do(r.Context(), c, src)
			if err == nil {
				reply(w, s)
				return
			}
		}
		http.Error(w, err.Error(), 400)
	})
	return m
}

func listen(dir, name string) (net.Listener, error) {
	p := filepath.Join(dir, name)
	s, err := os.Lstat(p)
	if err == nil {
		if s.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("not a socket: %s", name)
		}
		if err = os.Remove(p); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(p, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func lock(dir string) (*os.File, error) {
	if err := config.Private(dir); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("daemon already running")
	}
	return f, nil
}

type Options struct {
	NoPrefetch bool
	Idle       time.Duration
	Config     config.Config
	Live       bool
	Software   bool
	Mode       string
}

func Serve(ctx context.Context, o Options) error {
	if o.Mode != "" && o.Mode != "stream" && o.Mode != "per-track" {
		return errors.New("invalid output mode")
	}
	dir := config.Runtime()
	f, err := lock(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	data := config.Data()
	df, err := lock(data)
	if err != nil {
		return err
	}
	defer df.Close()
	cache := config.Cache()
	cf, err := lock(cache)
	if err != nil {
		return err
	}
	defer cf.Close()
	entries, err := os.ReadDir(cache)
	if err != nil {
		return err
	}
	for _, x := range entries {
		if x.IsDir() && strings.HasPrefix(x.Name(), "run-") {
			if err = os.RemoveAll(filepath.Join(cache, x.Name())); err != nil {
				return err
			}
		}
	}
	work, err := os.MkdirTemp(cache, "run-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	log, err := diag.Open(data)
	if err != nil {
		return err
	}
	defer log.Close()
	player, err := output.New(o.Config, o.Live)
	if err != nil {
		return err
	}
	player.Log = log
	defer player.Dispose()
	var root *os.Root
	if o.Config.Library != "" {
		if !filepath.IsAbs(o.Config.Library) {
			return errors.New("library must be an absolute directory")
		}
		root, err = os.OpenRoot(o.Config.Library)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	backend := struct {
		*media.Preparer
		*output.Player
	}{&media.Preparer{Log: log, Work: work, Library: root, Node: o.Config.Node, Live: o.Live, Software: o.Software}, player}
	l, err := listen(dir, "control.sock")
	if err != nil {
		return err
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	prefetch := !o.NoPrefetch
	log.Record(diag.Event{Event: "daemon_start", Dry: !o.Live, Prefetch: &prefetch})
	defer log.Record(diag.Event{Event: "daemon_end"})
	e, err := engine.New(ctx, backend, engine.Options{
		File: filepath.Join(data, "state.json"), Idle: o.Idle, Dry: !o.Live, Mode: o.Mode,
		NoPrefetch: o.NoPrefetch,
	})
	if err != nil {
		return err
	}
	defer func() { cancel(); <-e.Done() }()
	wl, err := listen(dir, "web.sock")
	if err != nil {
		return err
	}
	defer wl.Close()
	wh, err := webHandler(e, !o.Live, root, o.Config)
	if err != nil {
		return err
	}
	done := make(chan error, 2)
	start := func(l net.Listener, h http.Handler) *http.Server {
		s := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
		go func() { done <- s.Serve(l) }()
		return s
	}
	control := start(l, api(e, func(v string) (engine.Source, error) { return resolve(v, !o.Live) }))
	defer control.Close()
	ui := start(wl, wh)
	defer ui.Close()
	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		return err
	}
}
