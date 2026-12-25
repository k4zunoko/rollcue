package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/k4zunoko/rollcue/internal/config"
	"github.com/k4zunoko/rollcue/internal/engine"
	"github.com/k4zunoko/rollcue/internal/server"
)

var version = "0.1.0-dev"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

const usage = `Usage: rollcue COMMAND [arguments]
  serve [--dry-run | --live] [--no-prefetch]
                                   Start daemon (offline by default)
  status | queue                   Show state and queue (JSON)
  watch                            Stream state updates (SSE)
  play SOURCE | add SOURCE         Replace or append; add starts if idle
  skip | stop | clear              Skip current / stop all / clear pending
  rm ID | move ID POSITION         Edit pending queue (positions start at 1)
  lock on|off                      Persist output lock; on also stops
  mode stream|per-track            Choose output mode (resets receiver)
  version | help
`

func run(args []string, out, ew io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return 0
	}
	var err error
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(out, "rollcue", version)
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
	case "serve":
		err = serve(args[1:], ew)
	default:
		err = client(args, out)
	}
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(ew, "rollcue:", err)
		return 1
	}
	return 0
}

func serve(args []string, ew io.Writer) error {
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	f.SetOutput(ew)
	dry := f.Bool("dry-run", false, "offline (default)")
	live := f.Bool("live", false, "enable real receiver output and downloads")
	path := f.String("config", config.Path(), "private JSON configuration")
	noPrefetch := f.Bool("no-prefetch", false, "prepare only the current track, not the next one")
	software := f.Bool("software", false, "skip VA-API encoding")
	mode := f.String("mode", "stream", "stream or per-track")
	idle := f.Duration("idle", 8*time.Second, "empty session hold time")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *idle < 0 || (*dry && *live) {
		return errors.New("invalid serve arguments")
	}
	c, err := config.Load(*path)
	explicit := false
	f.Visit(func(x *flag.Flag) {
		if x.Name == "config" {
			explicit = true
		}
	})
	if err != nil && (!errors.Is(err, os.ErrNotExist) || explicit || *live) {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	return server.Serve(ctx, server.Options{
		Idle: *idle, Mode: *mode, Software: *software, Live: *live, Config: c,
		NoPrefetch: *noPrefetch,
	})
}

func client(args []string, out io.Writer) error {
	c := engine.Command{Op: args[0]}
	n := len(args)
	bad := errors.New("invalid arguments; see rollcue help")
	switch c.Op {
	case "queue", "status":
		if n != 1 && (n != 2 || args[1] != "--json") {
			return bad
		}
		c.Op = "status"
	case "stop", "skip", "clear", "watch":
		if n != 1 {
			return bad
		}
	case "play", "add":
		if n != 2 {
			return bad
		}
		c.Source = args[1]
		if !strings.Contains(c.Source, "://") {
			p, err := filepath.Abs(c.Source)
			if err != nil {
				return err
			}
			c.Source = p
		}
	case "lock", "mode":
		if n != 2 {
			return bad
		}
		c.Value = args[1]
	case "rm", "move":
		if (c.Op == "rm" && n != 2) || (c.Op == "move" && n != 3) {
			return bad
		}
		id, err := strconv.Atoi(args[1])
		if err != nil {
			return bad
		}
		c.ID = id
		if n == 3 {
			c.To, err = strconv.Atoi(args[2])
			if err != nil {
				return bad
			}
		}
	default:
		return bad
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(config.Runtime(), "control.sock"))
	}}
	defer tr.CloseIdleConnections()
	h := http.Client{Transport: tr, Timeout: 6 * time.Second}
	var res *http.Response
	var err error
	if c.Op == "watch" {
		h.Timeout = 0
		res, err = h.Get("http://rollcue/api/v1/events")
	} else if c.Op == "status" {
		res, err = h.Get("http://rollcue/api/v1/status")
	} else {
		b, _ := json.Marshal(c)
		res, err = h.Post("http://rollcue/api/v1/command", "application/json", bytes.NewReader(b))
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if c.Op == "watch" && res.StatusCode == 200 {
		_, err = io.Copy(out, res.Body)
		return err
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != 200 {
		return errors.New(strings.TrimSpace(string(b)))
	}
	var buf bytes.Buffer
	if err = json.Indent(&buf, b, "", "  "); err != nil {
		return err
	}
	_, err = buf.WriteTo(out)
	return err
}
