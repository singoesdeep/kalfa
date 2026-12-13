# codex stderr fixtures

Stderr of a failed `codex exec` in the two shapes the 2026-12-07 outage
showed (docs/HANDOFF.md H3, "The outage's cause line"). No full recording
was kept, so these are rebuilt around the rmcp line HANDOFF quotes, in the
`tracing` format codex logs with (ADR 0317).

- `rmcp-only.txt`: only the MCP client inside codex logged an ERROR.
- `rmcp-and-error.txt`: codex's own final ERROR sits between rmcp lines.
