package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/k4zunoko/rollcue/internal/proc"
)

func (p *Preparer) download(ctx context.Context, url, dir string) (string, string, error) {
	node := p.Node
	if node == "" {
		node = "node"
	}
	runtime := "node"
	if node != "node" {
		runtime += ":" + node
	}
	base := []string{"--ignore-config", "--no-cache-dir", "--no-playlist", "--playlist-items", "1", "--match-filters", "!is_live & !is_upcoming", "--no-progress", "--quiet", "--socket-timeout", "20", "--retries", "1", "--js-runtimes", runtime, "--limit-rate", "4M", "--print", "after_move:title", "--no-simulate"}
	for attempt := 0; attempt < 2; attempt++ {
		stage, err := os.MkdirTemp(dir, "dl-")
		if err != nil {
			return "", "", errors.New("cannot stage download")
		}
		args := append([]string{}, base...)
		format := "bv*[height<=1080][vcodec^=avc1]+ba[acodec^=mp4a]/bv*[height<=1080]+ba/b[height<=1080]"
		if attempt == 1 {
			format = "b[height<=720]/b"
		}
		args = append(args, "-f", format, "-o", filepath.Join(stage, "media.%(ext)s"), "--", url)
		c := proc.Command(ctx, "yt-dlp", args...)
		out, diag := proc.Limited{Max: 8192}, proc.Limited{Max: 32768}
		c.Stdout, c.Stderr = &out, &diag
		err = c.Run()
		if err == nil {
			files, _ := filepath.Glob(filepath.Join(stage, "media.*"))
			if len(files) != 1 {
				return "", "", errors.New("expected one finite YouTube video")
			}
			title := strings.Join(strings.Fields(string(out.B)), " ")
			runes := []rune(title)
			if len(runes) > 240 {
				title = string(runes[:240])
			}
			return files[0], title, nil
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		msg := strings.ToLower(string(diag.B))
		switch {
		case strings.Contains(msg, "private video"):
			return "", "", errors.New("private YouTube video")
		case strings.Contains(msg, "unavailable"), strings.Contains(msg, "404"):
			return "", "", errors.New("YouTube video unavailable")
		case strings.Contains(msg, "403"):
			if attempt == 0 {
				os.RemoveAll(stage)
				select {
				case <-ctx.Done():
					return "", "", ctx.Err()
				case <-time.After(time.Second):
				}
				continue
			}
			return "", "", errors.New("YouTube HTTP 403")
		default:
			return "", "", errors.New("yt-dlp failed; check installation and video availability")
		}
	}
	return "", "", errors.New("download failed")
}
