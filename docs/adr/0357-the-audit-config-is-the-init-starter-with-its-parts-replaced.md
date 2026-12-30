# 0357. The audit config is the init starter with its parts replaced, and an unmeasured test keeps it at parallel 1

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
`audit.RenderConfig` puts commands, file names, test names and finding ids from
an unknown project into a YAML file. The task asks for `jsstr.Encode` for the
commands, but that writes JSON: DEL, U+0085, U+2028 and U+2029 stay raw, and
yaml.v3 refuses the first and reads the others as line breaks, in comments too.

The task also leaves open whether an e2e command with an unknown peak, and a
test command that was not run at all, hold `policy.parallel` at 1.

## Decision
- `config.StarterConfigWith` builds the text from the same constants as
  `ExampleConfigFor`. It looks for the parallel and setup lines only in the
  part after the gates, so no gate text can be mistaken for them.
- A gate text of only comments counts as empty: `gates: []`, then the comments.
- `config.YAMLString` is `jsstr.Encode` with those characters, and U+FEFF,
  U+FFFE and U+FFFF, written as `\uXXXX`. `config.YAMLUnsafe` names them, and
  every audit comment line has them replaced by spaces as a whole.
- Every test and e2e result counts for `parallel`, whatever its outcome. One
  without a peak, because it was not run or the OS did not report it, gives 1.
  So does one that needs setup: the peak of a test run that stopped on missing
  dependencies says nothing (ADR 0356). An e2e command alone also gives 1,
  since no test command was measured.

## Consequences
- A change to the starter in `kalfa init` reaches the audit config by itself.
  Rewording the two replaced lines fails a test.
- A project whose e2e tool is not installed gets parallel 1 even when its unit
  tests are small. The user has to raise it, or run the audit again.
- `kalfa init` still writes its setup line with plain `jsstr.Encode`. Its
  commands are fixed strings, so it does not matter there.
- A comment may differ from the command by the replaced characters.

## Alternatives considered
- **Marshalling a config with yaml.v3.** It loses the starter's comments, which
  explain the settings.
- **Counting only checks that passed for `parallel`.** A failing test suite is
  what the first run is likely to fix, and then it needs its memory.
- **Changing `jsstr.Encode`.** It must stay `JSON.stringify` byte for byte.
