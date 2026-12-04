# 0028. The spec/plan interview stays on in the panel and is answered over a stdin pipe, one line per question

- **Status:** accepted
- **Task:** P3
- **Reversal cost:** trivial

## Context
docs/PANEL.md (P3) asks whether the `spec`/`plan` interview works when stdin is a pipe,
and, if not, to force `--no-interview`. `runInterview` in `src/cli/program.ts` calls
`askQuestions` (`src/plan/generate.ts`), whose agent call uses its own stdio pipes and
never touches `process.stdin`, and then reads each answer with
`readline/promises` `createInterface({ input: process.stdin, output: process.stdout })`
and `rl.question(...)`.

Checked with a child that has the same shape (a delay, then a readline loop of two
questions) spawned with `stdio: ['pipe', 'pipe', 'pipe']`:
- writing one line after each prompt appears answers each question, and an empty line
  takes the suggested answer — it works over a pipe;
- writing both lines up front answered the first question and **lost the second**:
  readline emits a line nobody is waiting on as a plain `line` event, and `question`
  only takes lines that arrive while it is pending.

## Decision
- The catalog does not force `--no-interview`. `spec` and `plan` are marked
  `acceptsInput`; their jobs get a piped stdin (unless `noInterview` is set, in which case
  stdin is `'ignore'`, like every other command's).
- `POST /api/jobs/:id/input { text }` writes exactly one line (`text + '\n'`); text with
  `\r` or `\n` in it is refused with 400, and input to a finished job or one that does
  not read stdin with 409.
- Each line sent is also recorded in the job's output as a chunk tagged `stdin`, so a
  replayed console reads as the conversation it was.

## Consequences
- The panel can run the interview. The UI (P4) must send one answer per prompt it has
  seen — an answer typed before its question is printed is silently dropped by the CLI.
- Output chunks have three stream tags (`stdout`, `stderr`, `stdin`), not two.
- A job left waiting for an answer waits until it is answered or cancelled.

## Alternatives considered
- Forcing `--no-interview`: simpler, but drops the interview that the spec says is the
  operator's only chance to steer the plan, when nothing prevents it from working.
- Buffering input in the panel until a prompt is detected in the output: fragile
  (depends on the prompt's text) and unnecessary if the UI sends one line per prompt.
