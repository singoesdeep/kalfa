# 0377. Codex web search is found by its `--search` flag, and a flag before `exec` is backed by a config key

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** trivial

## Context

A codex researcher needs web search turned on, and Kalfa did not know how the
installed CLI takes it. Observed with codex-cli 0.172.0, without a model call:

- `codex exec --help` has no `--search`, and `codex exec --search` is refused.
- `codex --help` lists `--search`, "Enable live web search". That output is in
  `internal/capability/testdata/codex-help.txt`.
- `codex --search exec --help` is accepted.
- A made-up value for the config key `web_search` is refused with the list
  `disabled`, `cached`, `indexed`, `live`.

None of this shows that a flag before `exec` has an effect on `codex exec`.

## Decision

- `web` is detected by the flag `--search`, first in `codex exec --help`, then in
  `codex --help`, which is run only when the first does not list it, or fails.
- The place is a `types.CodexSearch`: none, exec or top level. It is on
  `AgentCaps` as a fact about the CLI that `capabilities` does not change, on
  `capability.Choice` for a research task's producer only, and on
  `agents.InvokeOptions`.
- At exec, `--search` is added to the flags of exec. At the top level it goes
  before `exec`, and `-c web_search=live` is added after it as well.

## Consequences

- `kalfa doctor` shows `web probed` for every codex agent of such a CLI, builders
  and reviewers included, although Kalfa turns the search on for none of them.
- A codex that only has the config key and no flag has no `web`.
- Whether the search ran cannot be seen. The citations gate checks the result.
- Every detection with a codex agent starts one more process while the flag is not
  in the help of exec.

## Alternatives considered

- **Only the config key**: no help text documents it, so nothing could be
  detected.
- **Only the flag**: if it stops at the top level, the researcher would answer
  from memory, and nobody would be told.
- **A test call**: it costs money, and `kalfa doctor` promises to spend none.
