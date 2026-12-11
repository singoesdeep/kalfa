# 0286. `jsstr` owns Node-compatible JSON writing, UTF-8 decoding and `toLowerCase`, and every listed port site uses it

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
Review findings from the port runs listed sites where the Go output differs
from the TypeScript on unusual text:

- `ReviewResult.MarshalJSON` used `json.Marshal`, which HTML-escapes `<`,
  `>` and `&`. A caller whose encoder has `SetEscapeHTML(false)` could not
  undo it.
- `agents.stringifyIndented` (the claude `settings.json` and the codex
  `schema.json`) and `agents.stringifyJSON` (`--json-schema`) used a
  `json.Encoder`. It writes U+2028 and U+2029 as `\u2028` and `\u2029`, where
  `JSON.stringify` writes them raw. It also keeps a `json.RawMessage`'s string
  escapes, so `\u003c` stays as written, where `JSON.stringify(JSON.parse(...))`
  writes `<`.
- The git runner decoded output with `strings.ToValidUTF8`, which writes
  one U+FFFD for a whole run of invalid bytes. `ReadAdrs` did not decode at
  all. The panel's job decoder wrote one U+FFFD per invalid byte. Node's
  `Buffer.toString('utf8')` and `StringDecoder` write one U+FFFD per
  maximal subpart of an ill-formed sequence, the WHATWG rule. So `e9 e9`
  gives two, `e2 82 41` gives one and `A`, and `ed a0 80` gives three.
- `plan.normalizeFile` trimmed with `unicode.IsSpace`, which removes U+0085.
  It lowered with `strings.ToLower`, which maps U+0130 to `i` rather than
  `i` + U+0307, and never produces the final sigma.

There was no single place for these behaviours. Each site had its own
approximation.

## Decision
Add the following to `internal/jsstr` and use them at those sites:

- **`Marshal(v)` and `MarshalIndent(v, indent)`:** these are
  `JSON.stringify(v)` and `JSON.stringify(v, null, indent)` for any value
  that `encoding/json` can marshal. They are `FromGo` followed by `Encode`
  or the indented writer. No HTML escaping. U+2028 and U+2029 are raw.
  Numbers are in JavaScript's form. Integer-like keys come first. A
  `json.RawMessage` or `*Object` keeps its key order, but its strings and
  numbers are re-serialised.
  - `ReviewResult.MarshalJSON`, `agents.stringifyIndented` and
    `agents.stringifyJSON` call them.
  - This amends ADR 0174, whose text is updated in place. It also amends the
    clause in ADR 0170 that says a `json.RawMessage` in
    `InvokeOptions.OutputSchema` "is passed through". The RawMessage is now
    parsed and re-written as `JSON.stringify` would write the parsed value.
    Key order is still kept.
- **`DecodeUTF8(b)`:** this is `Buffer.from(b).toString('utf8')`, with one
  U+FFFD per maximal subpart. `git.decode` and `adr.ReadAdrs` use it.
- **`UTF8Decoder`:** this is `StringDecoder('utf8')`. Like Node, it holds
  back a trailing lead byte and the continuation bytes after it when the
  lead byte announces more bytes than have arrived. It decodes everything
  else with `DecodeUTF8`, and `End` decodes what is held back. The panel's
  private `utf8Decoder` is removed in favour of it.
- **`ToLowerCase(s)`:** this is `strings.ToLower` plus the two
  SpecialCasing mappings that JavaScript applies. U+0130 becomes `i` +
  U+0307. Σ becomes ς under Final_Sigma, checked as V8 checks it: a
  character that is both cased and case-ignorable, such as U+02B0, is
  skipped as case-ignorable. `plan.normalizeFile` uses it with
  `jsstr.Trim`.

Every expected value in the new tests was printed by Node v26.

## Consequences
- **Byte parity:** settings, schema, `--json-schema` and `ReviewResult`
  bytes match `JSON.stringify` for these characters. Invalid UTF-8 from git,
  from an ADR file or from a job's pipe decodes to the same string Node
  produces, and so has the same UTF-16 length and truncation counts.
- **Outer encoders still escape U+2028 and U+2029:** this toolchain's
  `encoding/json` runs on json/v2 (`GOEXPERIMENT=jsonv2`). It escapes
  U+2028 and U+2029 in a Marshaler's output whatever `SetEscapeHTML` says.
  `ReviewResult.MarshalJSON` therefore returns them raw, but a plain
  `json.Encoder` around it writes them escaped again. Text that must match
  `JSON.stringify` has to go through `jsstr.Marshal`, `jsstr.Stringify` or
  `jsstr.FromGo`, as the repository's writers already do. Do not rely on
  `encoding/json` directly.
- **Re-serialised RawMessage schemas:** a RawMessage schema written with
  escapes such as `\u003c` or `\u002f`, or with numbers such as `1.0`, is no
  longer passed through verbatim. It comes out as JavaScript would write it.
  The parsed document is unchanged.
- **Per-write differences:** the job decoder's per-write output can differ
  from Node's only where an invalid tail was held back. The concatenation
  is the same.
- **Unicode version:** `ToLowerCase` uses Go's Unicode tables. A character
  newer than one of the two Unicode versions in play may lower differently.
- **Other sites:** other sites with the same class of difference were not
  listed and are unchanged. They should move to these helpers when someone
  touches them:
  - the other `strings.ToValidUTF8` callers (`gc`, `panel/server.go`,
    `queue/plangoal.go`, and `spec`, which ADR 0235 records);
  - the per-byte `utf8.DecodeRune` loops (`agents/process.go`, `gates`,
    `journal/tail.go`, `notify`, `panel/paths.go`);
  - `strings.ToLower` in `adr.ParseAdr`;
  - the `json.Marshal` of a key or literal in `validation` messages, which
    HTML-escapes and which `jsstr` cannot serve because `jsstr` imports
    `validation`.
- **Writers already normalised:** `panel.sendJSON` (through `jsstr.FromGo`)
  and `kalfa doctor --json` (through `cli.stringifyIndent`) already undo
  `encoding/json`'s escapes, so they needed no change.

## Alternatives considered
- **Fix each site with its own private helper.** Rejected. That is how the
  divergences arose, and ADR 0161 already makes `jsstr` the home for
  JavaScript string semantics.
- **Keep `json.Encoder` and post-process the `\u2028`/`\u2029` escapes.**
  Rejected. It would need a string-aware rewrite of the output, which
  `jsstr.Encode` already is.
- **Leave a `json.RawMessage` schema byte for byte as given (ADR 0170's
  pass-through).** Rejected. The TypeScript writes `JSON.stringify` of a
  parsed object, so escapes in the source never reach its output. The
  pass-through was only exact for input that was already in that form.
