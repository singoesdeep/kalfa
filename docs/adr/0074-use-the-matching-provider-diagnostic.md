# 0074. Use the matching provider diagnostic for waits and stop reasons

- **Status:** accepted
- **Task:** E1.1
- **Reversal cost:** trivial

## Context
ADR 0050 places provider error handling at the CLI boundary. Codex reports diagnostics on both stdout and stderr. Claude can provide a machine-readable terminal reason alongside result text. Selecting the first message after classification can lose the reset hint, and classifying the two Codex streams separately can hide fatal errors.

## Decision
Classify Codex JSONL error events and stderr together in the existing pattern order, with fatal patterns first. Use the first diagnostic that matches the winning pattern, with JSONL order followed by stderr for ties. For Claude, when the winning diagnostic is the terminal reason and the result has text, use that result as the readable message for the terminal reason.

## Consequences
The selected Codex diagnostic supplies both the reset hint and the stop reason. When multiple diagnostics match the same pattern, the first one can win even if a later one is more detailed. Claude retains its readable result when classification depends on a machine code.

## Alternatives considered
Giving one Codex stream unconditional precedence lets a transient diagnostic on that stream mask a fatal error on the other. Displaying Claude's terminal reason verbatim would lose the associated user-facing text.
