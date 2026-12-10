# 0159. Truncate the notify command in `validate` at 60 UTF-16 units and keep the TypeScript's split surrogate pair

- **Status:** accepted
- **Task:** T10
- **Reversal cost:** trivial

## Context
`kalfa validate` prints the notify command as `config.notify.command.slice(0, 60)`.
JavaScript's `slice` counts UTF-16 code units, so a command whose 60th unit
is the high half of a surrogate pair (an emoji, say) is cut in the middle of
the character. Node then writes the lone surrogate to stdout as U+FFFD
(`EF BF BD`). That is a TypeScript bug: the report shows a replacement
character the user never wrote. docs/GOPORT.md says to port such bugs, with
an ADR and a `// TODO(port):` comment, because every output line must match
byte for byte. Go strings are UTF-8, so a byte or rune slice would produce a
different line for any non-ASCII command.

## Decision
`internal/config`'s `sliceUTF16(s, n)` encodes the string with
`unicode/utf16`, keeps the first `n` units and decodes them; `utf16.Decode`
turns a lone surrogate into U+FFFD, which is the byte sequence Node writes.
`RenderValidate` uses it for the notify line, under a `// TODO(port):` naming
this record. `TestRenderValidate` pins the full line for a command whose cut
falls inside an emoji, captured from the TypeScript, and `TestSliceUTF16`
pins the unit counting and the split.

## Consequences
The Go report matches the TypeScript one for every command, including the
broken character. Fixing the bug later (cutting before an unpaired high
surrogate, or counting code points) has to change both implementations and
the expected text in the test together. Any other place that ports a JS
`slice` or `length` on user text must count UTF-16 units the same way
(`validation.StringLength` already does for lengths).

## Alternatives considered
- Slice by runes: never splits a character, but differs from the TypeScript
  for every command with astral characters before the 60th unit, breaking
  byte parity.
- Slice by bytes: can produce invalid UTF-8 and differs for any non-ASCII
  command.
- Fix the split in Go only: a silent behaviour difference, which the port's
  rules forbid.
