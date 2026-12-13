package main

import (
	"fmt"
	"io"
	"os"

	"attendancething/internal/cli"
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
		if len(args) > 1 {
			if args[1] == "-h" || args[1] == "--help" || args[1] == "-help" || args[1] == "help" {
				fmt.Fprint(stdout, cli.HelpText("version"))
				return 0
			}
			fmt.Fprintf(stderr, "version: unexpected arguments: %v\n", args[1:])
			fmt.Fprint(stderr, cli.HelpText("version"))
			return 2
		}
		fmt.Fprintf(stdout, "attendancething %s\n", versionInfo())
		return 0
	case "serve":
		return runServe(args[1:], stdout, stderr)
	default:
		return cli.Run(args, stdout, stderr, versionInfo())
	}
}

func usageText() string { return cli.UsageText() }
