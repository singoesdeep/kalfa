# 0154. Unrecognized keys are listed integer-like keys first, then sorted, because a Go map has no insertion order

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context
A strict zod object reports `Unrecognized key(s) in object: 'a', 'b'` with
the keys in JavaScript's own-property order: integer-like keys ascending,
then the other keys in the order they appear in the input (zod 3.25.76
prints `'2', '10', 'b', 'a'` for `{b, a, 10, 2}`). The Go schemas take
values decoded by `encoding/json` or `yaml.v3` into `map[string]any`, which
does not keep insertion order. Byte parity for this one message is
therefore impossible from the decoded value alone, and the port's rules
require the message text to match.

## Decision
`validation.ObjectKeys` decides the order, and every schema gets its
unknown keys through it (`validation.UnknownKeys`). It lists canonical
decimal keys below 2^32-1 first, in numeric order, as JavaScript does, then
every other key in byte order. When only one key is unrecognized, or the
unrecognized keys appear in the file in sorted order, the message is the
same as the TypeScript one.

## Consequences
The message differs from the TypeScript one only when two or more
unrecognized non-integer keys appear in the input out of byte order; the
set of keys, the path and the rest of the text are always the same. Parity
fixtures must not rely on that case, or must list such keys sorted. If exact
order is ever needed, a loader can decode objects into an order-preserving
type (for example by walking a `yaml.Node` or a `json.Decoder` token
stream) and `AsObject`, `ObjectKeys` and `UnknownKeys` (which takes the raw
decoded value, not a map, for this reason) can learn that type; schemas do
not change.

## Alternatives considered
- **An order-preserving object type for every decoded value now.** Exact,
  but every schema and every caller would have to handle a custom map type
  instead of `map[string]any`, for one message in an error case.
- **Go's map iteration order.** Random from run to run; output would not
  even be stable.
- **Plain byte-order sort of all keys.** Simpler, but needlessly differs
  from JavaScript for integer-like keys, whose order JavaScript fixes
  regardless of insertion.
