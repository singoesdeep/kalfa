package doctor

import "os"

// killSelf has no signal to use on Windows, where the signal test does not
// build.
func killSelf() { os.Exit(1) }
