// Command kalfa is the Go port of Kalfa (docs/GOPORT.md). Until the cutover
// the TypeScript CLI in src/ is the product; this binary grows package by
// package under internal/.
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
