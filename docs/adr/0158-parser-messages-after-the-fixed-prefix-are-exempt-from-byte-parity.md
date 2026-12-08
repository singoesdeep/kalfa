# 0158. Parser messages after the loader's fixed prefix come from Go's parsers and are exempt from byte parity

- **Status:** accepted
- **Task:** T3
- **Reversal cost:** moderate

## Context
The Go port must reproduce the TypeScript messages byte for byte
(docs/GOPORT.md). `loadConfig` and `loadPlan` in `src/config/load.ts` wrap
third-party parser errors: `<path> is not valid YAML: <message>` and
`<path> could not be parsed: <message>`, where `<message>` is whatever the
`yaml` npm package or `JSON.parse` (V8) throws, for example
`Unexpected end of JSON input` or `Source contains multiple documents;
please use YAML.parseAllDocuments() at line 2, column 1:` followed by a
source excerpt. The Go port may only use the standard library and
gopkg.in/yaml.v3, whose errors read differently (`yaml: line 2: did not
find expected node content`, `unexpected end of JSON input`). Reproducing
two parsers' error text, including V8's and the yaml package's position
excerpts, would mean reimplementing both parsers' error paths.

The two YAML libraries also disagree on input with more than one
document: the `yaml` package's `parse` throws, while `yaml.Unmarshal`
silently reads the first document.

## Decision
- `internal/config.LoadConfig` and `LoadPlan` keep the fixed parts exact:
  the resolved path, ` is not valid YAML: ` and ` could not be parsed: `.
  The text after that prefix is Go's own error text (`err.Error()` from
  yaml.v3, `encoding/json` or `os.ReadFile`), unchanged. This is an
  explicit exception to the byte-for-byte rule; everything else the loader
  writes (`no config at … — run \`kalfa init\` …`, `no plan at …` and the
  `FormatIssues` text for schema failures) stays byte-identical.
- YAML is read with a `yaml.Decoder`. No document at all (an empty or
  comment-only file) decodes to nil, as `parse` gives `null`, so the schema
  reports `(root): Expected object, received null` exactly as TypeScript
  does. A second document is a parse error with the message `source
  contains multiple documents`, so a file TypeScript rejects is rejected in
  Go too, with Go wording.
- Decoded YAML is normalised before parsing: every `map[any]any` becomes a
  `map[string]any` keyed as JavaScript stringifies the key
  (`validation.AsObject`); yaml.v3's `int` values are kept, since
  `validation.Number` accepts them. The document is decoded into a
  `yaml.Node` first, and every untagged scalar yaml.v3 would resolve as
  `!!timestamp` (`2001-12-14`) is retagged `!!str`, because yaml.v3 would
  otherwise produce a `time.Time` the schemas reject, where the `yaml`
  package's core schema gives a string and TypeScript accepts the file.

## Consequences
- Tests and parity checks must compare these two messages by prefix only;
  anything that matches on the parser's wording (a script grepping for
  `Unexpected token`) will not match the Go binary.
- Users see different, but equally specific, parse errors after the port.
- Remaining YAML 1.1/1.2 differences between yaml.v3 and the `yaml`
  package (for example `017` is octal 15 in yaml.v3 but 17 in the core
  schema, and yaml.v3 applies `<<` merge keys) are not normalised; they can
  change what a rare config parses to, not only the error text.

## Alternatives considered
- Hand-write messages that imitate V8 and the `yaml` package for common
  cases: brittle, never complete, and would still diverge for the excerpts
  the yaml package prints.
- Drop the parser text and print only the prefix: loses the line number
  that makes the error actionable.
- Decode with `yaml.Unmarshal` and ignore extra documents: silently accepts
  a file the TypeScript loader rejects.
