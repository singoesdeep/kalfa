# 0180. Prompt parity cases pass named arguments, and the Go prompt functions read a zero value as the TypeScript's absent argument

- **Status:** accepted
- **Task:** T9
- **Reversal cost:** trivial

## Context
`taskPrompt`, `retryPrompt` and `reviewPrompt` in `src/prompts/contract.ts`
take positional arguments, several optional with defaults (`completed = []`,
`prior = []`, `gateCommands = []`, `upcoming = []`) or tested for truthiness
(`adrInstructions`, `protectedCallout`, `diff`). The task fixes the Go
signatures (`string` for `adrInstructions` and `protectedCallout`, a slice
for the lists, `*Diff` for the diff) and says "empty means absent", but
leaves open how `testdata/parity/prompts/cases.json` encodes a call's
arguments, and how an absent argument travels from that file to both
implementations. A JSON `null` would reach the TypeScript as `null`, not
`undefined`, so a default would not apply and `null.length` would throw.

## Decision
- Each case is `{name, fn, args}` with `fn` one of `task`, `retry`,
  `review`, and `args` an object keyed by the TypeScript parameter names:
  `task`, `gateCommands`, `completed`, `adrInstructions`, `attempt`,
  `feedback`, `prior`, `protectedCallout`, `upcoming`, `diff`.
- An absent argument is a key left out of `args`, never `null`.
  `scripts/parity.mjs` passes `args.<name>` positionally, so it arrives as
  `undefined` and the TypeScript default applies. `args.task` lists every
  field and goes through `TaskSchema.parse`.
- The Go test decodes the same object with `encoding/json`; a left-out key
  decodes to `""`, a nil slice or a nil `*Diff`. The Go functions treat
  those zero values as absent: `""` is falsy in the TypeScript, and a nil
  slice has length 0 like the default `[]`. `TaskRef`, `PriorAttempt` and
  `Diff` carry JSON tags matching the TypeScript field names for this.
- Cases are sorted by name before the goldens are written; a duplicate name
  or an unknown `fn` throws.
- No input contains a carriage return: `.gitattributes` stores text as LF,
  so a golden with CRLF would be rewritten on commit.

## Consequences
The Go API cannot pass an empty `adrInstructions` or `protectedCallout` and
have it mean "present but empty". The TypeScript cannot tell them apart
either (both are falsy), so no output changes. A later caller that needs to
distinguish them must change the signature. A case that wants a TypeScript
`null` argument cannot be written; none of these functions accepts one.

## Alternatives considered
- Positional `args` arrays: shorter, but a case would have to spell out
  every earlier optional argument to reach a later one, and `null` holes
  would not be `undefined`.
- Pointer types (`*string`) for the optional strings: closer to
  `undefined`, but the task fixes the signatures and the TypeScript treats
  `""` and `undefined` the same.
