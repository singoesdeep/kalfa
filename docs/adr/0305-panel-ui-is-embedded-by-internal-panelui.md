# 0305. Embed the panel UI from `internal/panelui`, superseding the location part of ADR 0268

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** trivial

## Context
ADR 0268 put the `panelui` package in `src/panel/embed.go` (import path
`github.com/singoesdeep/kalfa/src/panel`) because the TypeScript server, its tests and
`scripts/copy-panel-assets.mjs` all read the UI from `src/panel/ui`, and a `go:embed` pattern
cannot reach outside its package directory. The cutover goal removes everything under `src/`, so
the UI and its embed package have to live under `internal/` first. This task moves them while the
TypeScript implementation still exists (it is deleted by later tasks of the same goal), so it had
to decide what the remaining TypeScript does in the meantime, and the task text did not say.

## Decision
`embed.go` and the whole `ui/` tree move with `git mv` to `internal/panelui/` (package `panelui`,
import path `github.com/singoesdeep/kalfa/internal/panelui`). The embed pattern, `FS()` and the UI
file contents are unchanged. `internal/panel` imports the new path; its "panel UI: served" test
walks `internal/panelui/ui` on disk. Everything else ADR 0268 decided (explicit embed list,
`fs.Sub(files, "ui")`, `NewServer` defaulting to `panelui.FS()`) still holds; only the location is
superseded.

The TypeScript side is repointed rather than left broken until it is deleted: the panel tests
import from `internal/panelui/ui`, `scripts/copy-panel-assets.mjs` copies from there into
`dist/panel/ui`, and `DEFAULT_UI_DIR` in `src/panel/server.ts` is `../../internal/panelui/ui/`
when the module runs as `.ts` (tsx, vitest) and `./ui/` when built.

## Consequences
GOPORT's layout rule (Go code only under `cmd/` and `internal/`) now holds without exception, and
`scripts/gofmt-check.mjs` covers `embed.go`. The `src/panel/ui` paths in the prose docs
(`docs/PANEL.md`, `docs/GOPORT.md`, ...) and in historical ADRs and review findings are stale
until the docs are rewritten for the cutover; ADRs are records and were not edited. The tsx/built
split in `DEFAULT_UI_DIR` is throwaway code that goes away with `src/`.

## Alternatives considered
Leaving the TypeScript tests and copy script pointing at `src/panel/ui`: no gate runs them any
more, but the TypeScript would be broken for the rest of the goal for no saving. Copying the UI
instead of moving it: two trees to keep identical, and the task requires `git mv` with history.
Moving the package to `internal/panel/ui` inside `internal/panel`: the task names
`internal/panelui`, and a separate package keeps the embed free of the server's imports.
