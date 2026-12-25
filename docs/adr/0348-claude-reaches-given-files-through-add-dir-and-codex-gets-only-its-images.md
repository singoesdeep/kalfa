# 0348. Claude reaches given files through `--add-dir`, and codex gets only its images

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context

A reviewer may be given files outside its working directory, such as
screenshots among a run's artifacts. `InvokeOptions` gained `Images` and
`ReadDirs`; the task says what claude does with both and what codex does with
images, but not what codex does with `ReadDirs`. `codex exec --help` (0.172.0)
describes `--add-dir` as directories that should be *writable*, and `--image`
as taking any number of values.

## Decision

- claude gets `--add-dir` for each directory that holds an image outside the
  working directory, then for each of `ReadDirs`, each once.
- codex gets `--image <path>` per image when `ImageFlag` is set. `ReadDirs` is
  ignored: its sandbox already reads outside the working directory.
- The images come after the `-` that stands for stdin and before
  `--output-last-message`, so the flag can take neither.

## Consequences

- A reviewer never gains write access through a file it was given to read. For
  claude that rests on its tool lists, as `--add-dir` itself does not say.
- Whoever adds a positional argument to the codex command has to keep it before
  the images.
- If codex ever restricts reads, `ReadDirs` needs a flag for it.

## Alternatives considered

- **`--add-dir` for codex too**: it would make a run's artifacts writable.
- **Copying given files into the worktree**: they would show up as changes the
  task made.
