# 0308. Take the version from the build (ldflags, else module version, else "dev") and cut releases from v* tags, superseding the version pin of ADR 0307

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
After the cutover (ADR 0307) `internal/cli/version.go` held
`const Version = "0.1.0"` and `TestVersion` pinned it, so every release
needed a source edit. The task asks for the version to come from the build:
`-ldflags -X` from the tag, else the module version `go install` stamps,
else `"dev"`, and for a tag-driven release workflow. Several details were
open:

- whether `v0.1.0` (tag / module version) prints as `v0.1.0` or `0.1.0`;
- how the frozen CLI parse-error goldens, which record the TypeScript's
  `0.1.0` as the `--version` output, keep passing when a test binary's
  version is no longer `0.1.0`;
- where the gofmt check in CI comes from, now that
  `scripts/gofmt-check.mjs` is gone (ADR 0307 replaced it with
  `go run ./internal/tools/gofmtcheck`);
- one release runner or a build matrix.

## Decision
- `internal/cli.Version` is a package `var string` with no initialiser, so
  `-X github.com/singoesdeep/kalfa/internal/cli.Version=<v>` can set it.
  An `init` replaces it with `selectVersion(Version, debug.ReadBuildInfo)`:
  the trimmed ldflags value when non-empty; else the main module's
  `BuildInfo.Main.Version`, but only when it is not empty or `"(devel)"`
  and the build info carries no `vcs` / `vcs.*` setting; else `"dev"`.
  `go install .../cmd/kalfa@v0.1.0` builds from the module cache and stamps
  no VCS settings, so it prints the module version. A plain `go build`
  inside a git checkout (Go 1.24+) stamps a VCS-derived pseudo-version such
  as `v0.0.0-20261211203616-3f7537b156bf` together with `vcs.revision`, and
  prints `dev`. A leading `v` followed by a digit is dropped from either
  source, so tag `v0.1.0`, `-X ...=0.1.0` and `go install ...@v0.1.0` all
  print `0.1.0`, the form kalfa has always printed.
- `TestSelectVersion` covers the selection table with fake build info;
  `TestVersionFromBuild` builds `./cmd/kalfa` with the release flags
  (`-trimpath -ldflags -X ...=0.1.0`, `CGO_ENABLED=0`) and with a plain
  `go build` in the checkout, and checks `--version` prints `0.1.0` and
  `dev`.
  `TestVersion` now expects `"dev"` (a test binary carries no module
  version), replacing ADR 0307's pin of `"0.1.0"`.
- `TestParseErrorGoldens` keeps the goldens frozen and, for a case whose
  whole expected stdout is `0.1.0\n` (the TypeScript's version), expects
  `Version + "\n"` instead. No golden file changes.
- `ci.yml` has one job, `go`, on ubuntu-latest, windows-latest and
  macos-latest: checkout, setup-go from `go.mod`, setup-node (commented as
  test-time only, for `internal/e2e`'s fake provider and the `node -e`
  gates), git identity, `go run ./internal/tools/gofmtcheck`,
  `go vet ./...`, `go test ./...`. The Node job is gone.
- `release.yml` runs on a pushed `v*` tag on one ubuntu-latest runner
  (`permissions: contents: write`). Version is the tag without its `v`.
  It cross-compiles linux/amd64, linux/arm64, darwin/amd64, darwin/arm64,
  windows/amd64 and windows/arm64 with `CGO_ENABLED=0 -trimpath
  -ldflags "-s -w -X ...Version=<version>"`, packages each as
  `kalfa_<version>_<os>_<arch>.tar.gz` (`.zip` for windows) holding the
  binary, `LICENSE` and `README.md` at the archive root, writes
  `SHA256SUMS` (sha256sum format) over the archives, checks the
  linux/amd64 binary prints the version, and runs
  `gh release create <tag> dist/* --verify-tag --generate-notes` with
  `GITHUB_TOKEN`, adding `--prerelease` when the version contains `-`.

## Consequences
- A release is just a pushed tag; no source edit bumps the version, and
  ADR 0307's "the version is pinned in two places" no longer holds.
- A build from a git checkout prints `dev` even when the checkout sits
  exactly on a release tag; only `-ldflags -X` or `go install ...@version`
  give a real version. Telling `go install` apart by the absence of `vcs.*`
  settings relies on the go command's current stamping behaviour; a build
  from an extracted source tarball (no `.git`) would also lack them, but its
  module version is then `(devel)`, so it still prints `dev`.
- The panel's ping reports the same build-derived version.
- Anything comparing `kalfa --version` output against `0.1.0` (the bench
  probe only checks it runs) must expect the build's version now.
- The release is not gated on tests in its own workflow; it relies on the
  tagged commit having passed CI. Binaries are unsigned and not notarised
  for macOS.
- A tag with a pre-release suffix is published as a pre-release.

## Alternatives considered
- **Keep the `v` (`v0.1.0`).** Matches the tag literally, but changes what
  `--version` has always printed and the archive names' usual convention
  (`kalfa_0.1.0_linux_amd64`); rejected.
- **A separate `ldflagsVersion` variable feeding `Version`.** Equivalent, but
  the task asks for `Version` itself to be settable; rejected as extra
  indirection.
- **Rewrite the parse-error golden file to a placeholder.** ADR 0307 froze
  those goldens; substituting at compare time leaves them untouched.
- **A build matrix with one runner per target, or GoReleaser.** Pure Go
  cross-compiles from one runner in seconds; a matrix needs artifact
  hand-off between jobs, and third-party release actions are excluded by
  the task.
