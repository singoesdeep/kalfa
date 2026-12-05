# 0068. Enforce the job stream backlog limit after live writes

- **Status:** accepted
- **Task:** P1.5
- **Reversal cost:** trivial

## Context
ADR 0043 checked the backlog before forwarding live output. The write that crossed the limit could leave a quiet job holding a stalled connection. Keep-alive comments could continue adding queued bytes.

## Decision
Replace the pre-write check in ADR 0043 with a check immediately after each live output frame and keep-alive comment. Both use the pending bytes at the end of replay plus the existing 8 MiB allowance. Destroy the response and run its close handlers as soon as the queued bytes exceed that limit. The SSE keep-alive method accepts an optional limit so the job route can supply its replay-adjusted value.

## Consequences
The write that exceeds the limit can briefly allocate one additional frame before the response is destroyed. A client may lose that frame and any earlier queued frames, and can reconnect to replay output still retained by the job.

## Alternatives considered
Checking periodically would leave the excess queued until the next timer tick. Predicting the encoded size before each write would require accounting for SSE and HTTP framing without using the response's measured backlog.
