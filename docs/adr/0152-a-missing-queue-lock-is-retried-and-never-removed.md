# 0152. A missing queue lock is retried at once and never removed; only a lock read as stale twice is removed

- **Status:** accepted
- **Task:** F1.1
- **Reversal cost:** trivial

## Context
Finding `20261208-123741:F1.3:1` holds. In `withQueueLock`
(`src/queue/file.ts`), `lockHolder` reported a lock file that did not exist
(ENOENT, an ordinary release by its holder) as `{ text: '', stale: true }`. A
waiter that hit ENOENT on both of its reads passed
`again.stale && again.text === holder.text` and ran
`rmSync(path, { force: true })`. A third edit that created the lock with
`openSync(path, 'wx')` between that second read and the `rmSync` lost its
live lock. The waiter then took its own lock, and two edits ran at once. No
crashed holder was needed. ADR 0146's Consequences say a real conflict
"needs a crashed holder and two concurrent edits at once", which is wrong
for this path.

## Decision
- `lockHolder` returns `{ missing, text, stale }`. A missing file is
  `missing: true, stale: false`.
- `withQueueLock` retries the exclusive create at once (`continue`) when the
  first read finds the lock missing, and removes nothing.
- The stale-takeover `rmSync` runs only when both reads actually read the
  file (`!again.missing`), both judged it stale, and the text is unchanged.
- This corrects ADR 0146's race description. ADR 0146's decision stays in
  force, so it is not superseded. The remaining takeover race needs a holder
  that is actually gone (a dead pid, or an unreadable pid older than the
  timeout) and two waiters at once. Both waiters read the same stale text.
  One removes the lock and creates its own, and the other can still remove
  that new lock between its second read and its `rmSync`. A normal release
  can no longer cause a lock to be removed.

## Consequences
- Edits that queue up behind a live holder that finishes normally always
  serialize, so the lost update finding T3:1 addresses cannot happen on this
  path.
- The narrow stale-takeover race in ADR 0146 is still there. Closing it would
  need an atomic compare-and-delete, which Node's fs does not provide
  portably (for example, a rename-to-claim scheme). That is a larger change
  and is out of scope here.
- `tests/queue-lock-race.test.ts` opens the window deterministically by
  wrapping `node:fs`'s `readFileSync`. A refactor that stops reading the lock
  through `readFileSync` must keep that test meaningful.

## Alternatives considered
- Keeping `stale: true` for a missing file and checking `text !== ''` before
  removing. This works too, but it overloads the empty string. An empty lock
  file (a holder that crashed between create and write) is a real, readable,
  stale state, and must stay distinct from "no file".
- Closing the whole takeover race now with a rename-based claim. Rejected
  because it goes beyond the finding and would rework the lock protocol that
  ADR 0146 chose.
