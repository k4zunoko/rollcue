package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/k4zunoko/rollcue/internal/config"
	"github.com/k4zunoko/rollcue/internal/engine"
	"github.com/k4zunoko/rollcue/internal/library"
	"github.com/k4zunoko/rollcue/web"
)

func webHandler(e *engine.Engine, dry bool, root *os.Root, c config.Config) (http.Handler, error) {
	origin := c.WebOrigin
	if origin == "" {
		origin = "http://127.0.0.1:8765"
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || origin != u.Scheme+"://"+u.Host || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))) {
		return nil, errors.New("web_origin must be an exact HTTPS origin or loopback HTTP origin (no trailing slash)")
	}
	m := api(e, func(v string) (engine.Source, error) {
		if name, ok := strings.CutPrefix(v, "library:"); ok {
			if err := library.Check(root, name); err != nil {
				return engine.Source{}, err
			}
			return engine.Source{Kind: "library", Value: name}, nil
		}
		if !strings.HasPrefix(v, "https://") {
			return engine.Source{}, errors.New("choose a library file or HTTPS YouTube URL")
		}
		return resolve(v, dry)
	})
	m.HandleFunc("GET /api/v1/library", func(w http.ResponseWriter, r *http.Request) {
		files, err := library.List(root)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		reply(w, files)
	})
	static, _ := fs.Sub(web.StaticFS, "static")
	m.Handle("GET /", http.FileServerFS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'")
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != u.Host || (c.WebLogin != "" && r.Header.Get("Tailscale-User-Login") != c.WebLogin) {
			http.Error(w, "untrusted host or login", 403)
			return
		}
		if r.Method == "POST" && r.Header.Get("Origin") != origin {
			http.Error(w, "untrusted origin", 403)
			return
		}
		m.ServeHTTP(w, r)
	}), nil
}

func events(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		ctrl := http.NewResponseController(w)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			s, changed, err := e.Observe(r.Context())
			if err != nil {
				return
			}
			b, err := json.Marshal(s)
			if err != nil {
				return
			}
			ctrl.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err = fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			if ctrl.Flush() != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-e.Done():
				return
			case <-changed:
			case <-ticker.C:
			}
		}
	}
}
