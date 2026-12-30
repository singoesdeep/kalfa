# 0370. `kalfa init` finds the end of the gate list by its last line, and leaves the screenshot gate out when that line is missing

- **Status:** accepted
- **Task:** T8
- **Reversal cost:** trivial

## Context
`ConfigFor` adds a commented screenshot gate after the starter's commented lint
gate. The starter templates must not change, so there is no placeholder for it,
and `ConfigFor` has no error to return when it cannot find the place. The task
also leaves open what counts as the tool's name "as a word" in a script, and
which package manager wins when a directory has several lockfiles.

## Decision
- `screensMarker` in `internal/config/initfiles` is the full last line of the
  lint gate. The gate is inserted right after its first occurrence. A base
  without the line is returned without the gate.
- A test requires both starters to have the line exactly once, directly before
  `policy:`.
- A tool's name in a script is a word when no ASCII letter, digit, `_` or `-`
  touches it: `vite-node` does not run vite, `node_modules/.bin/vite` does.
- The package manager is the first word of what `runner.DetectSetup` returns, so
  several lockfiles are resolved as they are for `isolation.setup`:
  `package-lock.json` first.

## Consequences
- Rewording the lint gate's last line, or adding a gate after it, fails a test
  until the marker is changed too.
- The gate and `isolation.setup` never name different package managers for the
  same directory.
- A project with a stale `package-lock.json` beside its real lockfile gets npm
  in both places.

## Alternatives considered
- **Splitting the template at an exported constant.** Safer than matching text,
  but it touches the templates the task keeps fixed.
- **Failing `kalfa init` when the line is missing.** A missing suggestion is no
  reason to write no config.
- **`\b` as the word boundary.** It finds `vite` in `vite-node` and `next` in
  `next-sitemap`.
