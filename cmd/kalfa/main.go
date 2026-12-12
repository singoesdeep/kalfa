// Command kalfa is Kalfa. It began as the Go port of the TypeScript CLI
// (docs/GOPORT.md); since the cutover (ADR 0307) it is the only kalfa.
package main

import (
	"context"
	"os"

	"github.com/singoesdeep/kalfa/internal/cli"
)

func main() {
	cwd, err := os.Getwd()
	if err != nil {
		os.Stderr.WriteString("kalfa: " + err.Error() + "\n")
		os.Exit(1)
	}
	isTTY := false
	if info, err := os.Stdout.Stat(); err == nil {
		isTTY = info.Mode()&os.ModeCharDevice != 0
	}
	env := cli.Env{
		Cwd:         cwd,
		Stdin:       os.Stdin,
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		StdoutIsTTY: isTTY,
	}
	os.Exit(cli.Run(context.Background(), os.Args[1:], env))
}
