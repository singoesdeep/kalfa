# 0378. A codex researcher's final message is its document, whatever its sandbox

- **Status:** accepted
- **Task:** T7
- **Reversal cost:** moderate

## Context

A codex researcher is read-only by default (ADR 0342), so Kalfa has to write its
document. Open were what counts as a message wrapped in one code fence, and what
happens when the file cannot be written.

## Decision

- For a research task whose producer's provider is codex, `writeAnswer` in
  `internal/runner/research.go` writes the final message to the output before the
  first check of the product. It does so with a writable sandbox too, replacing
  whatever the agent wrote there itself.
- A message is one fenced block when its first line opens a fence marked
  `markdown`, `md` or nothing, and the first line that closes that fence, as
  CommonMark reads it, is the last line. Anything else is written as it is.
- Trailing white space becomes one newline. An empty message, or an empty block,
  writes nothing and is left to the check of the product. So is a directory in the
  place of the file.
- A link in the way, or a failure to write, fails the attempt with that reason. It
  does not end the run.
- `prompts.WithDocumentAsAnswer` is added after everything else in the prompt,
  because it overrides what is said before it about files and the final message.
  It also names the hosts of `policy.web_allow` and `policy.web_deny`.

## Consequences

- There is one way a codex document comes about, whatever the config says.
- A codex with a writable sandbox that writes the file and then answers with a
  short report has its file replaced by the report. The prompt tells it not to.
- A document in a plain fence that has fenced blocks of the same length inside is
  not unwrapped, and fails the citations gate. The retry can repair it.
- An empty answer on a later attempt leaves the document of the attempt before in
  place, which is then checked again.
- When codex exits with success but without any message, the invoker's text is its
  event log, as it is for every caller. That is then written, and the citations
  gate refuses it.

## Alternatives considered

- **Writing only when the sandbox is read-only**: the prompt and the way a
  document comes about would depend on a key that is about something else.
- **Taking the file when the agent wrote one**: two sources for one document, and
  a guess about which is meant.
- **Matching nested fences**: guesses what an unmarked inner fence means.
