# rollcue

AirPlay playout queue server for home TV, powered by Doubletake.

## Overview

`rollcue` is a single-binary media playout controller written in Go. It manages pre-buffering (*cue*), queueing, and gapless MPEG-TS playout (*roll*) to an AirPlay receiver via Doubletake, exposing a unified control plane for both CLI automation and a mobile-friendly Web GUI.

## Planned Architecture

- **Single Static Binary (`CGO_ENABLED=0`)**: Combines the background daemon (`rollcue serve`), fast CLI client (`rollcue status`, `play`, `add`, `skip`, `stop`, ...), and embedded Web GUI (`//go:embed`).
- **Dual-Scope HTTP / SSE API**:
  - `control.sock` (`0600` Unix domain socket) for trusted local / SSH CLI control.
  - `web.sock` / HTTP listener for mobile Web GUI operation (with Tailscale Serve or token auth).
- **Single-Actor Playout Engine**: Coordinates media preparation (`yt-dlp` / `ffmpeg`), 188-byte aligned MPEG-TS pacing & PTS tracking, and Doubletake session lifecycle without unintended receiver wakeups.

## Development

Requirements: Go 1.26+

```bash
# Run tests
make test

# Build single static binary (./bin/rollcue)
make build
./bin/rollcue version
```

## Status

Initial repository scaffold. Core engine, CLI, and Web GUI implementation are tracked across upcoming milestones.
