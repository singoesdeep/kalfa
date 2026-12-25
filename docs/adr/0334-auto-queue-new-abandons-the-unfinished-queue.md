# 0334. `kalfa auto --queue --new` ends the unfinished queue abandoned and starts a new one

- **Status:** accepted
- **Task:** none (found while starting a new queue on 2026-12-20)
- **Reversal cost:** low

## Context
A queue that stops resumably (interrupted, provider unavailable) has no end
reason, and while one exists `kalfa auto --queue` refuses to start another
(ADR 0135's rule). That protects work in progress, but nothing let a user
retire a queue they no longer want: the Go-port queue of 2026-12-08 stopped
at G5, the port was finished by other means, and eleven days later it still
blocked every new queue. `--new` already does this for chains (ADR 0320) and
was refused with `--queue`.

## Decision
`--new` is allowed with `--queue`. When a queue is unfinished, the new queue
first ends it with a new end reason, `abandoned`, under the queue's owner
claim, so a queue a live process still runs refuses the abandon instead of
having its state ended under it. Only the end reason changes (and a stale
`lastStop` is cleared): its goals keep their statuses, and its chains,
worktrees and branches stay as they are, for the user to take or collect. The
refusal without `--new` now names `--new`.

## Consequences
- An abandoned queue reads as finished everywhere that already checks the end
  reason: `kalfa status`, crash detection, `queue list`, `--resume`.
- No run ends `abandoned`: it is only ever written onto another queue, so it
  has no exit code in the queue reason table.
- Chains of the abandoned queue are not abandoned with it; `kalfa auto
  --resume` still finds an unfinished one of them. That is deliberate: a
  chain is the user's to keep or drop with `kalfa auto --new`.
