package main

import (
	"io"
	"os"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	return cli.Run(cli.BuildInfo{Version: version, Commit: commit, Date: date}, args, stdout, stderr)
}
