// Package media stages a bounded number of finite, local, normalized MP4s.
package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/k4zunoko/rollcue/internal/diag"
	"github.com/k4zunoko/rollcue/internal/engine"
	"github.com/k4zunoko/rollcue/internal/library"
	"github.com/k4zunoko/rollcue/internal/proc"
)

var local = []string{"-protocol_whitelist", "file", "-format_whitelist", "mov,matroska,webm,mpegts,avi,mpeg,flv,ogg,mp3,wav,flac,aac"}
var ff = []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-nostats"}

type Preparer struct {
	Log            *diag.Log
	Work, Node     string
	Live, Software bool
	Library        *os.Root
}

type streamInfo struct {
	Index                   int
	Codec                   string `json:"codec_name"`
	Type                    string `json:"codec_type"`
	Pix                     string `json:"pix_fmt"`
	Width, Height, Channels int
	Rate                    string `json:"sample_rate"`
	FPS                     string `json:"avg_frame_rate"`
	RFrame                  string `json:"r_frame_rate"`
	B                       int    `json:"has_b_frames"`
	SAR                     string `json:"sample_aspect_ratio"`
	Start                   string `json:"start_time"`
	Duration, Profile       string
	Disposition             struct {
		Cover int `json:"attached_pic"`
	}
}

type info struct {
	Streams []streamInfo
	Format  struct {
		Name     string `json:"format_name"`
		Duration string
	}
}

func number(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return -1
	}
	return v
}

func probe(ctx context.Context, path string) (info, error) {
	var i info
	args := append([]string{"-v", "error", "-show_streams", "-show_format", "-of", "json"}, local...)
	b, err := proc.Output(ctx, "ffprobe", append(args, path)...)
	if err != nil {
		return i, errors.New("ffprobe failed (unreadable or unsupported media)")
	}
	if err = json.Unmarshal(b, &i); err != nil || number(i.Format.Duration) <= 0 {
		return i, errors.New("expected finite media")
	}
	return i, nil
}

func (i info) streams() (v, a *streamInfo) {
	for k := range i.Streams {
		s := &i.Streams[k]
		if v == nil && s.Type == "video" && s.Disposition.Cover == 0 {
			v = s
		}
		if a == nil && s.Type == "audio" {
			a = s
		}
	}
	return
}

func (i info) compatible(v, a *streamInfo) bool {
	if len(i.Streams) != 2 || !slices.Contains(strings.Split(i.Format.Name, ","), "mp4") || v == nil || a == nil {
		return false
	}
	video := v.Codec == "h264" && v.Width == 1920 && v.Height == 1080 && v.FPS == "30/1" && v.RFrame == "30/1" && v.B == 0 && v.Pix == "yuv420p" && v.SAR == "1:1"
	audio := a.Codec == "aac" && a.Profile == "LC" && a.Channels == 2 && a.Rate == "44100"
	aligned := math.Abs(number(v.Start)) < 0.001 && math.Abs(number(a.Start)) < 0.001 && number(v.Duration) > 0 && math.Abs(number(v.Duration)-number(a.Duration)) < 0.08
	return video && audio && aligned
}

func (p *Preparer) normalize(ctx context.Context, path, out string) (string, float64, error) {
	route := func(name string) {
		p.Log.Record(diag.Event{Event: "normalize_route", Track: diag.TrackFrom(ctx), Route: name})
	}
	i, err := probe(ctx, path)
	if err != nil {
		return "", 0, err
	}
	v, a := i.streams()
	if v == nil && a == nil {
		return "", 0, errors.New("no playable streams")
	}
	duration := number(i.Format.Duration)
	if i.compatible(v, a) {
		route("copy")
		args := append([]string{"-nostdin", "-v", "error", "-xerror"}, local...)
		args = append(args, "-i", path, "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
		if _, err = proc.Output(ctx, "ffmpeg", args...); err == nil {
			return path, duration, nil
		}
	}
	input := append(append([]string{}, local...), "-i", path)
	vm, am := "1:v", "1:a"
	primary := v
	if v == nil {
		primary = a
		input = append(input, "-f", "lavfi", "-i", "color=c=black:s=1920x1080:r=30")
	} else {
		vm = fmt.Sprintf("0:%d", v.Index)
	}
	if a == nil {
		input = append(input, "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo")
	} else {
		am = fmt.Sprintf("0:%d", a.Index)
	}
	if d := number(primary.Duration); d > 0 && d < duration {
		duration = d
	}
	vf := "setpts=PTS-STARTPTS,fps=30,scale=1920:1080:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1,pad=1920:1080:(ow-iw)/2:(oh-ih)/2,setsar=1"
	af := "asetpts=PTS-STARTPTS,aresample=44100"
	if v != nil {
		af += ",apad"
	}
	for _, hw := range []bool{true, false} {
		args := append([]string{"-y"}, ff...)
		if hw {
			if _, err := os.Stat("/dev/dri/renderD128"); err != nil || p.Software {
				continue
			}
			args = append(args, "-vaapi_device", "/dev/dri/renderD128")
		}
		args = append(args, input...)
		args = append(args, "-map", vm, "-map", am)
		if hw {
			route("vaapi")
			args = append(args, "-vf", vf+",format=nv12,hwupload", "-c:v", "h264_vaapi")
		} else {
			route("cpu")
			args = append(args, "-vf", vf+",format=yuv420p", "-c:v", "libx264", "-threads", "4", "-preset", "veryfast")
		}
		args = append(args, "-g", "30", "-bf", "0", "-b:v", "5M", "-af", af, "-c:a", "aac", "-ac", "2", "-b:a", "160k", "-t", fmt.Sprintf("%.6f", duration), "-shortest", "-movflags", "+faststart", out)
		if _, err = proc.Output(ctx, "ffmpeg", args...); err == nil {
			r, err := probe(ctx, out)
			if err != nil {
				return "", 0, err
			}
			vo, ao := r.streams()
			if vo == nil || ao == nil {
				return "", 0, errors.New("normalization produced incomplete media")
			}
			return out, number(r.Format.Duration), nil
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
	}
	return "", 0, errors.New("ffmpeg normalization failed")
}

func (p *Preparer) Prepare(ctx context.Context, s engine.Source) (*engine.Asset, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	dir, err := os.MkdirTemp(p.Work, "track-")
	if err != nil {
		return nil, errors.New("cannot create track cache")
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(dir)
		}
	}()
	path, title := s.Value, ""
	switch s.Kind {
	case "youtube":
		if !p.Live {
			return nil, errors.New("downloads disabled in dry-run")
		}
		end := p.Log.Start(ctx, 0, "download")
		path, title, err = p.download(ctx, s.Value, dir)
		end(err)
		if err != nil {
			return nil, err
		}
	case "library":
		end := p.Log.Start(ctx, 0, "stage")
		path, err = library.Stage(ctx, p.Library, s.Value, dir)
		end(err)
		if err != nil {
			return nil, err
		}
	case "file":
	default:
		return nil, errors.New("unknown source kind")
	}
	end := p.Log.Start(ctx, 0, "normalize")
	path, d, err := p.normalize(ctx, path, filepath.Join(dir, "ready.mp4"))
	end(err)
	if err != nil {
		return nil, err
	}
	keep = true
	return &engine.Asset{Path: path, Title: title, Duration: d, Release: func() { os.RemoveAll(dir) }}, nil
}
