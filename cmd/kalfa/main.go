// Command kalfa is the Go port of Kalfa (docs/GOPORT.md). Until the cutover
// the TypeScript CLI in src/ is the product; this binary grows package by
// package under internal/.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "kalfa (Go port): not usable yet; see docs/GOPORT.md")
	os.Exit(1)
}
