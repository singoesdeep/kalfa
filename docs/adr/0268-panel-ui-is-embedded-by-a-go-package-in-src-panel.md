# 0268. Embed the panel UI from a Go package in `src/panel`, `panelui`, outside `internal/`

- **Status:** accepted
- **Task:** T12
- **Reversal cost:** moderate

## Context
docs/GOPORT.md (G5) puts all Go code under `cmd/` and `internal/` and says the Go panel serves the
existing UI from `src/panel/ui` "embedded with `go:embed`". A `//go:embed` pattern can only name
files in its own package's directory or below it, so `internal/panel` cannot embed `../../src/panel/ui`.
The UI cannot move or be copied either: `tests/panel-ui-static.test.ts` walks every file under
`src/panel/ui`, `scripts/copy-panel-assets.mjs` copies that directory into `dist/`, and the
TypeScript server serves it from there. A Go file inside `src/panel/ui` would be walked, copied and
served by those.

## Decision
`src/panel/embed.go` is package `panelui` (import path `github.com/singoesdeep/kalfa/src/panel`),
with `//go:embed ui/index.html ui/icons.svg ui/css ui/js` and `func FS() fs.FS` returning
`fs.Sub(files, "ui")`. It imports nothing but `embed` and `io/fs`. `internal/panel.NewServer` uses
`panelui.FS()` when `ServerOptions.UI` is nil. No file is added inside `src/panel/ui`.

## Consequences
The UI has one source tree for both servers, and the Go binary needs nothing on disk. The cost is a
Go package outside `internal/`: `scripts/gofmt-check.mjs` checks only `cmd/` and `internal/`, so
`embed.go` must be kept gofmt-clean by hand (it is), and anyone reading GOPORT's layout has to know
about this exception. The embed list is explicit: a new top-level file or directory in
`src/panel/ui` (e.g. `ui/img`) is not served until it is added to the pattern; the "panel UI:
served" test walks the disk, not the embedded FS, so it fails when that happens. Files whose names
start with `.` or `_` inside `css/` and `js/` are skipped by `go:embed` and would fail the same test.

## Alternatives considered
A `go generate` step copying `src/panel/ui` into `internal/panel/ui`: two copies to keep in sync,
and a stale copy would ship silently. Moving the UI under `internal/`: breaks the TypeScript build,
its tests and the asset copy script. A Go file inside `src/panel/ui`: walked and shipped by the
TypeScript tooling.
