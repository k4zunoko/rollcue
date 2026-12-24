// Package media prepares finite local media. Dry-run has no network sender.
package media

import (
	"context"
	"errors"
	"github.com/k4zunoko/rollcue/internal/engine"
	"github.com/k4zunoko/rollcue/internal/proc"
	"math"
	"strconv"
	"strings"
	"time"
)

var local = []string{"-protocol_whitelist", "file", "-format_whitelist", "mov,matroska,webm,mpegts,avi,mpeg,flv,ogg,mp3,wav,flac,aac"}

type Backend struct{}

func (*Backend) Prepare(ctx context.Context, s engine.Source) (*engine.Asset, error) {
	if s.Kind != "file" {
		return nil, errors.New("offline: local files only")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	args := append([]string{"-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1"}, local...)
	b, err := proc.Output(ctx, "ffprobe", append(args, s.Value)...)
	if err != nil {
		return nil, err
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil || math.IsNaN(d) || math.IsInf(d, 0) || d <= 0 {
		return nil, errors.New("need finite media")
	}
	return &engine.Asset{Path: s.Value, Duration: d}, nil
}
func (*Backend) Play(ctx context.Context, _ string, a *engine.Asset) error {
	if a == nil {
		<-ctx.Done()
		return ctx.Err()
	}
	args := append([]string{"-nostdin", "-v", "error", "-re"}, local...)
	args = append(args, "-i", a.Path, "-c", "copy", "-f", "null", "-")
	_, err := proc.Output(ctx, "ffmpeg", args...)
	return err
}
func (*Backend) Close() {}
