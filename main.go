package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// Stamped at build time with -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
var (
	version = "dev"
	commit  = ""
	date    = ""
)

func versionInfo() string {
	s := version
	if commit != "" {
		s += "-" + commit
	}
	if date != "" {
		s += " " + date
	}
	return s
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText())
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintf(stdout, "attendancething %s\n", versionInfo())
		return 0
	case "serve":
		return runServe(args[1:], stdout, stderr)
	default:
		fmt.Fprint(stderr, usageText())
		return 2
	}
}

func usageText() string {
	return strings.Join([]string{
		"usage: attendancething <command>",
		"",
		"commands:",
		"  serve      run the HTTP server (see serve --host/--port/--db)",
		"  version    print version and exit",
		"",
	}, "\n")
}
