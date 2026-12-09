# 0250. Port `src/config/init.ts` as `internal/config/initfiles`, with the templates in `internal/config`

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
`init.ts` needs `resolveExecutable` (internal/doctor) and `detectSetup`
(internal/runner). Both `internal/doctor` and `internal/runner` import
`internal/config`, so `internal/config` cannot import them back. The task
named a new package `internal/config/initfiles`, or functions taken as
parameters, as the ways out.

## Decision
`internal/config/templates.go` holds the pure-text templates
(`ExampleConfig` is `EXAMPLE_CONFIG`, `ExampleConfigFor(codexAvailable)` is
`exampleConfig`, `ExamplePlan`, `AgentSkill`, `SetupPlaceholder`) and has no
imports. `internal/config/initfiles` holds `StarterFiles`, `CodexOnPath`,
`WriteStarterFiles` and `ConfigFor`, importing `internal/config`,
`internal/doctor`, `internal/runner` and `internal/jsstr`. `kalfa init` in
`internal/cli` calls `initfiles`. The TypeScript `STARTER_FILES` constant is
`StarterFiles(true)`; there is no separate variable.

Because a Go raw string cannot hold a backtick, each template is a constant
expression of raw-string pieces with each backtick spliced in as the interpreted string "`". The text was
produced once from the parity goldens in testdata/parity/init, and
`TestInitTemplatesParity` compares the constants with them byte for byte.

## Consequences
No cycle, and `internal/config` stays a leaf as other packages assume. Callers
that want the init behaviour must import a second package. The Go text
was produced once by a throwaway script that is not committed, so a future
template change means hand-editing the constants around their backticks;
`TestInitTemplatesParity` against the regenerated goldens is the guard.

## Alternatives considered
Taking `resolveExecutable` and `detectSetup` as function parameters keeps
everything in `internal/config` but pushes wiring onto every caller and
departs from the TypeScript signatures more. Moving `ResolveExecutable` or
`DetectSetup` into `internal/config` would put PATH search and lockfile
detection in the config package for one caller. `go:embed` of the goldens
would make the parity test compare a file with itself.
