# 0058. Request autopilot stop through the run lock

- **Status:** accepted
- **Task:** A3
- **Reversal cost:** moderate

## Context
The existing stop command kills the process tree. Windows uses a forced kill, which gives the chain no opportunity to save the interruption checkpoint, journal event or report required by ADR 0051.

## Decision
When the lock names `kalfa auto`, write a local stop request keyed by its PID and acquisition time. The engine polls for the request and checks it at round and follow-up boundaries. It aborts via the runner's existing signal, saves the interruption through the normal chain end path and releases the lock. The stop command waits up to 30 seconds for the owner to release the lock. Ordinary runs keep using the existing tree kill.

## Consequences
The request works on Windows and POSIX and follows the same invocation even as the run ID changes. A stalled process may exceed the wait. In that case the command exits nonzero and the request remains pending so the owner can checkpoint when it responds.

## Alternatives considered
Force-killing and then reconstructing the checkpoint from another process can lose live run evidence and races with new lock acquisition. A local socket would also support cooperative cancellation but requires another listener and endpoint lifecycle.
