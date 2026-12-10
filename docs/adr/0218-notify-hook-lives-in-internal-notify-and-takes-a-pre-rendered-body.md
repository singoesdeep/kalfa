# 0218. The notify hook lives in `internal/notify` and takes a pre-rendered JSON body plus an `Env` of the KALFA_* fields

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
`src/cli/notify.ts` sits under `src/cli/`, which would map to `cmd/kalfa/`
by GOPORT's one-package-per-directory rule. But `internal/auto` and
`internal/queue` will call it, and Go code under `internal/` cannot import
`cmd/`. The TypeScript `notify` is generic over its payload type: each
caller (single run, autopilot chain, queue) builds a payload with its own
keys in its own order, and `notify` serialises it with
`JSON.stringify(payload, null, 2)`. Go has no structural typing that gives
one function all three shapes with their key orders. The task fixed the
signature (`Env`, `Notify(cfg config.Notify, env Env, body string, cwd
string) string`). Some details were still open:
- which errors become "could not be started" and which become "failed",
  since Go's process API does not have Node's synchronous throw vs `'error'`
  event split
- where JavaScript's `String(number)` for `KALFA_COST_USD` comes from:
  `internal/jsstr` has no number formatter, and `validation.FormatNumber` is
  the one every package already uses (`jsstr` itself calls it)
- how a hook killed by a signal is reported
- how stderr is decoded.

## Decision
- The package is `internal/notify`, file `notify.go`. It imports only
  `config`, `jsstr`, `process` and `validation`.
- `Env` carries exactly the payload fields the TypeScript reads for the
  environment. Zero values stand in for missing fields (`?? ''` and `?? 0`).
  The caller renders `body` itself with `jsstr` in its own key order, and
  `Notify` writes it to stdin unchanged.
- `Notify` returns the warning, or `""` where the TypeScript returns
  `undefined`.
- A failure in `exec.Cmd.StdinPipe` or `Start` returns
  `notify command could not be started: <err.Error()>`. A `Wait` error that
  is neither an `*exec.ExitError` nor `exec.ErrWaitDelay` returns
  `notify command failed: <err.Error()>`. Both have the TypeScript prefix
  byte for byte and Go's error text after it, marked `// TODO(port):` as in
  ADR 0168.
- `KALFA_COST_USD` uses `validation.FormatNumber`. That is the repository's
  `String(number)`, so `1.5` becomes `1.5` and `1e-7` becomes `1e-7`.
- An exit code of -1 (killed by a signal, POSIX) is written as `null`, as
  Node's `close` code is: `notify command exited null: …`.
- stderr is collected into one buffer and decoded once after `Wait`. The
  decoder replaces each maximal invalid subpart with one U+FFFD. It is a
  copy of the `internal/gates` decoder (ADR 0167), the same way
  `internal/agents` copies it. Then it is trimmed with `jsstr.Trim` and cut
  with `jsstr.Slice(…, 0, 400)`. A surrogate pair split at 400 becomes
  U+FFFD, which is how `jsstr.Slice` handles it (compare ADR 0159).

## Consequences
- `internal/auto`, `internal/queue` and `cmd/kalfa` can all call the hook.
- Callers must keep `body` and `env` consistent, because nothing checks
  that `env.Event` matches the `event` key in `body`. A mismatch gets
  whatever `env.Event` says for both the `on` filter and `KALFA_EVENT`.
- The text after "could not be started:" or "failed:" differs from Node's.
  Nothing parses it.
- The decoder now exists in three places. If it changes, all three must
  change together. A shared package would remove that, but it is out of
  scope here.

## Alternatives considered
- **`cmd/kalfa`.** It cannot be imported by `internal/auto` or
  `internal/queue`.
- **A `Notify(cfg, payload any, …)` that marshals the payload.** Each
  caller would need ordered-map plumbing to get the TypeScript key order,
  and the env fields would need reflection or a payload interface. A
  pre-rendered body is simpler and byte-exact.
- **Treating every start error as "failed".** Node reports many spawn
  failures through the `'error'` event, such as a missing cwd. But Go's
  `Start` failing is literally "could not be started", and the gates port
  made the same mapping (ADR 0168).
