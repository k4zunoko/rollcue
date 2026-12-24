package main

import (
	"fmt"
	"io"
	"os"

	"github.com/k4zunoko/rollcue/web"
)

var version = "0.0.1-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	// Ensure embedded Web GUI scaffold is linked into the single binary.
	if _, err := web.StaticFS.ReadFile("static/index.html"); err != nil {
		fmt.Fprintf(stderr, "rollcue: embedded web asset missing: %v\n", err)
		return 1
	}

	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "rollcue %s\n", version)
		return 0
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	case "serve", "play", "add", "queue", "skip", "stop", "status", "watch", "lock":
		fmt.Fprintf(stderr, "rollcue: command %q is not implemented yet (initial scaffold)\n", args[0])
		return 2
	default:
		fmt.Fprintf(stderr, "rollcue: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `rollcue (%s) - AirPlay playout queue server, CLI, and Web GUI

Usage:
  rollcue <command> [flags]

Commands (planned):
  serve     Run the playout daemon (Unix control socket + HTTP/SSE + Web GUI)
  status    Show current playback and queue status
  play      Replace or start playback immediately
  add       Append media file or URL to the queue
  queue     Inspect or edit queued items
  skip      Advance to the next queued item
  stop      Stop playback and close the AirPlay session
  watch     Stream live state updates over SSE
  lock      Toggle output lock to prevent accidental TV wakeups
  version   Print version information
  help      Show this help message
`, version)
}
