# 0160. Parity goldens replace each whole input-file path with a bare `<PATH>`, and the state round-trip saves through a no-op `setRunMeta({})`

- **Status:** accepted
- **Task:** T11
- **Reversal cost:** moderate

## Context
The task asks `scripts/parity.mjs` to replace absolute paths in outputs with
`<PATH>`, but does not say which part of a path to replace. The loader's
messages carry the resolved file path, e.g. `C:\…\config\x\kalfa.yaml is not
valid:`. If only the case directory were replaced, the result
(`<PATH>\kalfa.yaml` on Windows, `<PATH>/kalfa.yaml` on Linux) would depend
on the platform. The Go parity tests run on both.

The task also asks for "the exact text StateStore writes after load+save".
`StateStore` has no `save()`. It writes only from its constructor, and only
when it migrated the file, or from a mutating method.

## Decision
- Each absolute path the code under test reports for an input file is
  replaced as a whole with the literal `<PATH>`, longest path first, on the
  raw string before JSON encoding:
  - config errors: `ConfigError.path`;
  - plan errors: `ConfigError.path`;
  - `validate` stdout: both `resolve(caseDir, 'kalfa.yaml')` and
    `resolve(caseDir, 'kalfa.plan.json')`.

  The script throws instead of writing a golden that still contains the
  repository root, the case directory or the temp directory it created.
  - *Amended in T4:* the state round-trip scrubs JSON text (the state file,
    and `JSON.stringify` of what `readStateFile` returned), where a Windows
    backslash is doubled, so it replaces each path as JSON spells it
    (`scrubJson`), not the raw spelling `scrub` uses. Neither text holds those
    paths today, so the goldens did not change when this was fixed;
    `assertClean` already checked the escaped spelling and would have thrown.
    The script has no test harness of its own: the check is regenerating
    every golden with `npm run parity` and seeing no diff. A Go test does the
  same replacement with the paths it resolved itself, then compares bytes.
- Paths that are data inside an input are not touched, for example
  `planPath` and `worktree` in a state file.
- State: `loaded` comes from `readStateFile(input)`. Then the file is copied
  to `<mkdtemp>/.kalfa/state.json` and opened with
  `new StateStore(tmp, record.runId, record.planPath)`, which loads it and
  migrates it if needed. It is saved with `store.setRunMeta({})`. The file is
  read back as `rewritten`, and the temp directory is removed.
- The validate goldens come from running
  `node --import tsx src/cli/main.ts validate -c kalfa.yaml -p kalfa.plan.json`
  in the case directory. Every case is one that succeeds, because the golden
  holds stdout only.

## Consequences
- The goldens are byte-identical on Windows and POSIX, and the Go side needs
  only a string replace.
- A golden cannot tell the config path from the plan path. Where both appear
  (`validate`), the line prefix (`config  ` / `plan    `) does.
- The state round-trip relies on `setRunMeta({})` flushing unconditionally. If
  `StateStore` gains a real save or stops flushing on empty updates, the
  script must follow.
- Any golden that contains `<PATH>` followed by a separator was produced by a
  different convention and is wrong.

## Alternatives considered
- Replace the case directory and normalise the following separator to `/`,
  giving `<PATH>/kalfa.yaml`. This keeps the file name, but the Go tests would
  have to re-create the separator normalisation, and a message that embeds
  the path twice would need it twice. Rejected as more surface for no
  information the case does not already give.
- Write `rewritten` with `JSON.stringify(record, null, 2)` in the script.
  Rejected because it would not exercise `StateStore`'s own write path, which
  is what the Go store must match.
