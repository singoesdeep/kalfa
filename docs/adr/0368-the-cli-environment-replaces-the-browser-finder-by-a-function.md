# 0368. The CLI environment replaces the browser finder with a function that returns a browser

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
`kalfa snap` must be testable without a real browser, through a field of
`cli.Env`. The task leaves the field's type open. `browser.Finder` already has
injectable parts of its own (`Getenv`, `LookPath`, `IsFile`).

## Decision
`Env.FindBrowser` is a `func() (browser.Browser, error)`. nil means
`browser.Finder{}.Find`. The command calls it after its options and the URL are
parsed, and hands the result to `browser.Shoot`.

## Consequences
- A test returns a stub's path, or `browser.ErrNotFound`, in one line.
- Another command that needs the browser can use the same field.
- The search order and `KALFA_BROWSER` cannot be tested through `Env`; the tests
  of `internal/browser` cover them.
- A test that leaves the field nil and gets past the parsing reaches the real
  machine. Every test of `kalfa snap` has to set it.

## Alternatives considered
- **A `browser.Finder` value in `Env`.** Its zero value is the real machine too,
  but each test would have to fake a PATH lookup to name one file.
- **Setting `KALFA_BROWSER` in the tests.** It needs no field, but a test that
  forgets it starts the user's browser, and "no browser" cannot be expressed.
