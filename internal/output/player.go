package output

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/k4zunoko/rollcue/internal/config"
	"github.com/k4zunoko/rollcue/internal/diag"
	"github.com/k4zunoko/rollcue/internal/engine"
	"github.com/k4zunoko/rollcue/internal/proc"
)

type Player struct {
	Log       *diag.Log
	session   int64
	streaming bool
	cfg       config.Config
	creds     *os.File
	rx        *receiver
	high      int64
	lastClose time.Time
	capture   io.Writer
	sessions  atomic.Int64
	pid       atomic.Int64
}

func New(c config.Config, live bool) (*Player, error) {
	p := &Player{cfg: c, high: -1, capture: io.Discard}
	if !live {
		return p, nil
	}
	if _, err := netip.ParseAddr(c.Target); err != nil || !filepath.IsAbs(c.Doubletake) || !filepath.IsAbs(c.Credentials) || c.DeviceID == "" {
		return nil, errors.New("live output needs target IP, device_id and absolute doubletake/credentials paths")
	}
	if _, err := exec.LookPath(c.Doubletake); err != nil {
		return nil, errors.New("Doubletake not executable")
	}
	var err error
	p.creds, err = snapshot(c.Credentials, c.DeviceID)
	return p, err
}

func (p *Player) Dispose() {
	p.Close()
	if p.creds != nil {
		p.creds.Close()
	}
}

func (p *Player) Stats() (int64, int64) { return p.sessions.Load(), p.pid.Load() }

type receiver struct {
	log           *diag.Log
	session       int64
	started       chan struct{}
	line          []byte
	skipLine      bool
	cmd           *exec.Cmd
	w             *os.File
	done, offline chan struct{}
	err           error
	once          sync.Once
	suffix        string
}

// Drain stderr without publishing device IDs, addresses, tokens or paths.
func (r *receiver) Write(b []byte) (int, error) {
	if r.started != nil {
		<-r.started
	} // publish session_start before parsing even the first line
	r.rates(b)
	s := r.suffix + strings.ToLower(string(b))
	for _, marker := range []string{"connection refused", "connection reset", "broken pipe", "no route to host", "network is unreachable", "receiver disconnected", "pairing failed", "authentication failed"} {
		if strings.Contains(s, marker) {
			r.once.Do(func() { close(r.offline) })
			break
		}
	}
	r.suffix = s[max(0, len(s)-64):]
	return len(b), nil
}

func (p *Player) open(ctx context.Context, path string) error {
	if gap := 2*time.Second - time.Since(p.lastClose); gap > 0 && p.creds != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(gap):
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	mode := "stream"
	if path != "-" {
		mode = "per-track"
	}
	started := func() {
		p.session = p.sessions.Add(1)
		p.Log.Record(diag.Event{Event: "session_start", Session: p.session, Mode: mode, Dry: p.creds == nil})
	}
	if p.creds == nil {
		started()
		return nil
	}
	cmd := proc.Command(context.Background(), p.cfg.Doubletake, "-target", p.cfg.Target, "-device-id", p.cfg.DeviceID, "-timing", "ntp", "-creds", "/proc/self/fd/3", "-video-source", path)
	r := &receiver{log: p.Log, started: make(chan struct{}), cmd: cmd, done: make(chan struct{}), offline: make(chan struct{})}
	cmd.Stderr = r
	cmd.ExtraFiles = []*os.File{p.creds}
	if p.rx != nil {
		return errors.New("receiver already active")
	}
	if path == "-" {
		rd, w, err := os.Pipe()
		if err != nil {
			return err
		}
		defer rd.Close()
		cmd.Stdin = rd
		r.w = w
	}
	if err := cmd.Start(); err != nil {
		if r.w != nil {
			r.w.Close()
		}
		return errors.New("cannot start Doubletake")
	}
	p.rx = r
	started()
	r.session = p.session
	close(r.started)
	p.pid.Store(int64(cmd.Process.Pid))
	go func() {
		r.err = cmd.Wait()
		r.finishLine()
		close(r.done)
	}()
	return nil
}

func (p *Player) Close() {
	r := p.rx
	p.rx = nil
	if r != nil {
		if r.w != nil {
			r.w.Close()
		}
		select {
		case <-r.done:
		default:
			syscall.Kill(-r.cmd.Process.Pid, syscall.SIGINT)
			select {
			case <-r.done:
			case <-time.After(2 * time.Second):
				syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
				<-r.done
			}
		}
		p.lastClose = time.Now()
	}
	if p.session != 0 {
		p.Log.Record(diag.Event{Event: "session_end", Session: p.session})
		p.session = 0
	}
	p.pid.Store(0)
	p.high = -1
	p.streaming = false
}

func pacer(a *engine.Asset, offset float64) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	pace := []string{"-re", "-readrate_initial_burst", "0", "-readrate_catchup", "1"}
	args = append(args, pace...)
	if a != nil {
		args = append(args, "-protocol_whitelist", "file", "-format_whitelist", "mov", "-i", a.Path, "-map", "0:v:0", "-map", "0:a:0", "-c", "copy")
	} else {
		args = append(args, "-f", "lavfi", "-i", "color=s=1920x1080:r=30")
		args = append(args, pace...)
		args = append(args, "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-c:v", "libx264", "-threads", "2", "-preset", "ultrafast", "-tune", "zerolatency", "-bf", "0", "-g", "30", "-c:a", "aac")
	}
	return append(args, "-output_ts_offset", fmt.Sprintf("%.6f", offset), "-mpegts_copyts", "1", "-mpegts_flags", "+resend_headers+initial_discontinuity", "-muxdelay", "0", "-flush_packets", "1", "-f", "mpegts", "pipe:1")
}

// boundedPipe refreshes the deadline per write and interrupts it on cancel.
type boundedPipe struct {
	ctx context.Context
	w   *os.File
	mu  sync.Mutex
}

func (b *boundedPipe) Write(p []byte) (int, error) {
	b.mu.Lock()
	if err := b.ctx.Err(); err != nil {
		b.mu.Unlock()
		return 0, err
	}
	err := b.w.SetWriteDeadline(time.Now().Add(25 * time.Second))
	b.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return b.w.Write(p)
}

func (p *Player) Play(ctx context.Context, mode string, a *engine.Asset) (result error) {
	if mode == "per-track" {
		if a == nil {
			return errors.New("no per-track asset")
		}
		if err := p.open(ctx, a.Path); err != nil {
			return err
		}
		defer p.Close()
	} else if !p.streaming {
		if a == nil {
			return errors.New("no active stream")
		}
		if err := p.open(ctx, "-"); err != nil {
			return err
		}
		p.streaming = true
	}
	phase := "track"
	if a == nil {
		phase = "fill"
	}
	end := p.Log.Start(ctx, p.session, phase)
	defer func() { end(result) }()
	if r := p.rx; mode == "per-track" && r != nil {
		// A finite file should end naturally. Bound a hung receiver without
		// imposing a second fixed duration limit on long videos.
		watchdog := time.NewTimer(time.Duration(a.Duration*float64(time.Second)) + 90*time.Second)
		defer watchdog.Stop()
		select {
		case <-r.done:
			select {
			case <-r.offline:
				return engine.ErrDisconnected
			default:
			}
			if r.err != nil {
				return errors.New("Doubletake exited with an error")
			}
			return nil
		case <-r.offline:
			return engine.ErrDisconnected
		case <-watchdog.C:
			return errors.New("file receiver timed out")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dst := p.capture
	r := p.rx
	var monitor chan struct{}
	if r != nil {
		monitor = make(chan struct{})
		bw := &boundedPipe{ctx: ctx, w: r.w}
		dst = bw
		go func() {
			defer close(monitor)
			select {
			case <-r.offline:
				cancel()
			case <-r.done:
				cancel()
			case <-ctx.Done():
			}
			bw.mu.Lock()
			r.w.SetWriteDeadline(time.Now())
			bw.mu.Unlock()
		}()
	}
	offset := 0.
	if p.high >= 0 {
		offset = float64(p.high)/90000 + .08
	}
	rel := &relay{dst: dst, high: &p.high}
	cmd := proc.Command(ctx, "ffmpeg", pacer(a, offset)...)
	cmd.Stdout = rel
	if p.Log != nil {
		rel.meter = newMeter(p.Log, p.session, diag.TrackFrom(ctx))
	}
	err := cmd.Run()
	if rel.meter != nil {
		rel.meter.stop()
	}
	cancel()
	if monitor != nil {
		<-monitor
		select {
		case <-r.offline:
			return engine.ErrDisconnected
		default:
		}
		select {
		case <-r.done:
			return errors.New("Doubletake stream ended")
		default:
		}
	}
	if err != nil {
		return errors.New("stream pacer or receiver pipe failed")
	}
	if len(rel.tail) > 0 {
		return errors.New("truncated TS packet")
	}
	return nil
}
