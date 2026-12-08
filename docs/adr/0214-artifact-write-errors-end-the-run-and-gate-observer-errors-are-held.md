# 0214. Artifact write errors end the run, gate observer errors are held until the gates finish, and a diff that cannot be captured is journalled

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** moderate

## Context
In `src/runner/runner.ts` the `ArtifactStore` calls (`attemptDir`, `write`,
`writeJson`, `sink`, `runSink`) throw when a directory or file cannot be
created, and a throw ends the run. The Go `ArtifactStore` (T2) returns these
failures as errors instead.

Three places do not fit the error-return rule of ADR 0211:

- The gate observer's callbacks are `gates.GateObserver` fields with no
  error result: `Sinks` opens the two artifact sinks, and `OnStart` and
  `OnFinish` write `command_started` and `command_finished` to the journal.
  In the TypeScript a throw there would leave `runGate`.
- `captureDiff` catches every error, including the git diff calls, and
  journals `artifact_failed` instead of failing the attempt.
- `artifactsDir` creates the attempt directory as a side effect of computing
  its path.

## Decision
- `(r *Runner) artifactsDir(taskID, attempt) (string, error)` returns `""`
  and nil when `Options.Artifacts` is nil. Otherwise it returns
  `Rel(AttemptDir(...))` and passes on `AttemptDir`'s error. Every caller
  returns that error, which ends the run as the throw does.
- `builder.prompt.md`, `builder.report.md`, `decision.json` and the builder
  sinks also return their errors and end the run.
- `gateObserver(ctx, taskID, attempt, folder, errp *error)` keeps the first
  error from a sink it could not open, or from a journal write, in `*errp`.
  A sink that cannot be opened makes `Sinks` return nil, so that gate runs
  without persisted streams. `runTaskAttempts` returns the held error once
  `gates.RunGates` returns. This follows how ADR 0211 handles `OnSpawn`.
- `captureDiff` runs `git diff HEAD`, writes `diff.patch`, runs
  `git diff HEAD --stat` and writes `diff.stat.txt`, in that order. Any
  error among the four is journalled as
  `artifact_failed {taskId, attempt, artifact: "diff", error}`, nothing is
  cited, and the attempt goes on. Only an error writing that journal event is
  returned.
- `decision.json` and the `builder.tools.jsonl` lines are marshalled from
  structs whose fields are in the TypeScript key order. They are written
  through `jsstr.StringifyIndent(raw, "  ")` (with a trailing newline) and
  `jsstr.Stringify`, so the text is `JSON.stringify`'s, with no HTML
  escaping.

## Consequences
- A gate whose sink cannot be opened still runs, and only then does the run
  end. The TypeScript would end before the gate's command ran. The
  difference is only visible when `.kalfa/` has become unwritable, and the
  next write would fail regardless.
- Callers of `artifactsDir` must handle an error. That is three call sites
  today, and lanes and review will add more.
- `decisionFile` has no `blocking` or `adrsRenumbered` field yet. The review
  task and the lanes task add them in the TypeScript key positions (after
  `reason`, and after `evidence`).

## Alternatives considered
- **Ignore artifact errors everywhere, as `ArtifactSink.Write` already
  does.** Rejected. The TypeScript ends the run on these, and evidence that
  silently fails to appear is the problem artifacts exist to solve.
- **Panic inside the observer callbacks and recover around `RunGates`.**
  Rejected for the same reasons as in ADR 0211.
- **Add an error result to `gates.GateObserver` callbacks.** Rejected
  because it changes `internal/gates`' API, which is outside this task, for
  one caller.
