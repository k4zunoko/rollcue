package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/k4zunoko/rollcue/internal/config"
	"github.com/k4zunoko/rollcue/internal/engine"
)

func TestResolveYouTube(t *testing.T) {
	for _, input := range []string{"https://youtu.be/abcdefghijk?t=30", "https://m.youtube.com/watch?v=abcdefghijk&list=mix", "https://www.youtube.com/shorts/abcdefghijk"} {
		s, err := resolve(input, false)
		if err != nil || s.Value != "https://www.youtube.com/watch?v=abcdefghijk" {
			t.Fatal(s, err)
		}
	}
	if _, err := resolve("https://youtu.be/abcdefghijk", true); err == nil {
		t.Fatal("offline download")
	}
	for _, input := range []string{"https://example.org/watch?v=abcdefghijk", "file:///tmp/video", "https://www.youtube.com/playlist?list=mix", "https://user@youtu.be/abcdefghijk", "http://youtu.be/abcdefghijk"} {
		if _, err := resolve(input, false); err == nil {
			t.Fatal("unexpected source", input)
		}
	}
}

func call(t *testing.T, client *http.Client, route, body, host, origin, login string) (int, string) {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequest(method, "http://rollcue"+route, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	req.Header.Set("Origin", origin)
	req.Header.Set("Tailscale-User-Login", login)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func unixClient(file string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", file)
	}}, Timeout: 4 * time.Second}
}

func TestServeScopesEventsAndRestart(t *testing.T) { // Keep sockaddr_un paths short, including on CI.
	d, err := os.MkdirTemp("", "rollcue-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	for env, sub := range map[string]string{"XDG_RUNTIME_DIR": "r", "XDG_DATA_HOME": "d", "XDG_CACHE_HOME": "c"} {
		t.Setenv(env, filepath.Join(d, sub))
	}
	lib := filepath.Join(d, "videos")
	if err = os.Mkdir(lib, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(lib, "clip.mp4"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	const host = "rollcue.example"
	const origin = "https://rollcue.example"
	const login = "test-user"
	o := Options{Config: config.Config{Library: lib, WebOrigin: origin, WebLogin: login}}
	uiPath := filepath.Join(config.Runtime(), "web.sock")
	ui := unixClient(uiPath)
	ctl := unixClient(filepath.Join(config.Runtime(), "control.sock"))
	defer ui.CloseIdleConnections()
	defer ctl.CloseIdleConnections()
	start := func() func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- Serve(ctx, o) }()
		stop := func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("daemon shutdown timed out")
			}
		}
		for until := time.Now().Add(2 * time.Second); ; {
			if st, err := os.Stat(uiPath); err == nil {
				if st.Mode().Perm() != 0600 {
					t.Fatal("socket mode")
				}
				break
			}
			if time.Now().After(until) {
				cancel()
				t.Fatal("not ready")
			}
			time.Sleep(time.Millisecond * 10)
		}
		return stop
	}
	stop := start()
	if err := Serve(t.Context(), o); err == nil {
		t.Fatal("second daemon started")
	}
	for _, row := range []struct {
		path, body, h, origin, login string
		code                         int
	}{{"/", "", host, "", login, 200}, {"/api/v1/status", "", "other.example", "", login, 403}, {"/api/v1/library", "", host, "", "", 403}, {"/api/v1/command", `{"op":"lock","value":"on"}`, host, "", login, 403}, {"/api/v1/command", `{"op":"add","source":"/etc/test.mp4"}`, host, origin, login, 400}, {"/api/v1/command", `{"op":"add","source":"library:../clip.mp4"}`, host, origin, login, 400}} {
		if code, _ := call(t, ui, row.path, row.body, row.h, row.origin, row.login); code != row.code {
			t.Fatalf("%s got %d want %d", row.path, code, row.code)
		}
	}
	if code, b := call(t, ui, "/api/v1/library", "", host, "", login); code != 200 || strings.TrimSpace(b) != `["clip.mp4"]` {
		t.Fatal(code, b)
	}
	res, err := ctl.Get("http://control/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(res.Body)
	read := func() engine.Snapshot {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		var s engine.Snapshot
		if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &s); err != nil {
			t.Fatal(err)
		}
		reader.ReadString('\n')
		return s
	}
	if s := read(); !s.Dry || s.Current != nil || s.Sessions != 0 || s.State != "idle" {
		t.Fatal(s)
	}
	if code, b := call(t, ui, "/api/v1/command", `{"op":"lock","value":"on"}`, host, origin, login); code != 200 {
		t.Fatal(code, b)
	}
	for !read().Locked {
	}
	res.Body.Close()
	stop()
	ctl.CloseIdleConnections()
	ui.CloseIdleConnections()
	stop = start()
	defer stop()
	if code, b := call(t, ctl, "/api/v1/status", "", "control", "", ""); code != 200 || !strings.Contains(b, `"locked":true`) || !strings.Contains(b, `"sessions":0`) {
		t.Fatal(code, b)
	}
}
