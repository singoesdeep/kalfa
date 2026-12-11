package cli

import (
	"runtime/debug"
	"strings"
)

// Version is Kalfa's version, as `kalfa --version` prints it.
//
// A release build sets it from the tag with
//
//	-ldflags "-X github.com/singoesdeep/kalfa/internal/cli.Version=0.1.0"
//
// When nothing sets it, init fills it from the module version the go command
// stamped into the binary (go install github.com/singoesdeep/kalfa/cmd/kalfa@v0.1.0),
// else "dev". See ADR 0308.
var Version string

func init() {
	Version = selectVersion(Version, debug.ReadBuildInfo)
}

// selectVersion picks the version to print: the -ldflags value when set,
// else the main module's version from the build info, else "dev".
//
// The module version counts only when the go command fetched the module at
// a version (go install .../cmd/kalfa@v0.1.0): such a build carries no vcs.*
// settings. A build inside a git checkout carries them, and its module
// version is a VCS-derived pseudo-version, so it gets "dev"; so does
// "(devel)". A leading "v" before a digit is dropped, so a v0.1.0 tag and
// go install @v0.1.0 both print 0.1.0.
func selectVersion(ldflags string, readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if v := strings.TrimSpace(ldflags); v != "" {
		return trimV(v)
	}
	if readBuildInfo == nil {
		return "dev"
	}
	info, ok := readBuildInfo()
	if !ok || info == nil {
		return "dev"
	}
	v := info.Main.Version
	if v == "" || v == "(devel)" {
		return "dev"
	}
	for _, s := range info.Settings {
		if s.Key == "vcs" || strings.HasPrefix(s.Key, "vcs.") {
			return "dev"
		}
	}
	return trimV(v)
}

// trimV drops the "v" of a version such as v0.1.0, and only there.
func trimV(v string) string {
	if len(v) > 1 && v[0] == 'v' && v[1] >= '0' && v[1] <= '9' {
		return v[1:]
	}
	return v
}
