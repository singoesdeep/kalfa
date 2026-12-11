# 0192. Map Windows hard-link failures to Node error codes, and check liveness on Windows as libuv does

- **Status:** accepted
- **Task:** T5
- **Reversal cost:** trivial

## Context
`tryCreateLock` in `src/state/lock.ts` refuses to take the lock when `linkSync` fails with
`EPERM`, `ENOTSUP`, `ENOSYS` or `EXDEV`, and names the code in its message (ADR 0024). In Go,
`os.Link` on Windows returns raw Win32 errors, not errno values, and Go's `syscall.EPERM` and
friends on Windows are invented constants that no system call returns. The task names
`ERROR_NOT_SUPPORTED` and `ERROR_INVALID_FUNCTION` as Windows failures to treat the same way
and asks for the mapping to be recorded. Liveness has the same gap: `process.kill(pid, 0)` on
Windows is libuv's `uv_kill`, which Go's standard library does not offer.

## Decision
`internal/state/lock.go` treats a link error as "no hard links" when `errors.Is` matches one of
`syscall.EPERM`, `ENOTSUP`, `ENOSYS`, `EXDEV` (reported under those names) on every platform.
On Windows, `link_windows.go` adds these Win32 errors, with the Node code each is reported as:

| Win32 error | Code | Why |
|---|---|---|
| `ERROR_ACCESS_DENIED` (5) | `EPERM` | libuv maps it to `UV_EPERM`, so Node reported `EPERM` here |
| `ERROR_PRIVILEGE_NOT_HELD` (1314) | `EPERM` | libuv maps it to `UV_EPERM` |
| `ERROR_NOT_SUPPORTED` (50) | `ENOTSUP` | libuv maps it to `UV_ENOTSUP` |
| `ERROR_INVALID_FUNCTION` (1) | `ENOSYS` | a filesystem without the operation (FAT32); libuv says `EISDIR`, which would hide the cause |
| `ERROR_NOT_SAME_DEVICE` (17) | `EXDEV` | libuv maps it to `UV_EXDEV` |

The message text is the TypeScript's, and the error wraps the link error as its cause.
`ERROR_ALREADY_EXISTS` is `fs.ErrExist`, the EEXIST case, and any other error is returned as is.

`IsProcessAlive` on Windows (`alive_windows.go`) mirrors `uv_kill(pid, 0)`: `OpenProcess` with
`PROCESS_QUERY_LIMITED_INFORMATION|SYNCHRONIZE`; `ERROR_ACCESS_DENIED` means alive and any
other failure means not alive; otherwise `GetExitCodeProcess`, alive when the code is
`STILL_ACTIVE` (259). A pid above `MaxUint32` is not alive. Elsewhere (`alive_other.go`) it is
`syscall.Kill(pid, 0)`, alive on success or `EPERM`.

## Consequences
On Windows, a lock directory the user cannot write to fails with the "does not support hard
links (EPERM)" message, as Node did, which misnames a permission problem as a filesystem one.
`ERROR_INVALID_FUNCTION` is reported as `ENOSYS` where Node would have thrown a raw `EISDIR`
error, so Go and TypeScript messages differ for that one case. A process that exited with code
259 reads as alive, as it does under libuv. Windows ignores the low two bits of a pid, so a pid
that is not a multiple of four can name a live process.

## Alternatives considered
- **Only `ERROR_NOT_SUPPORTED` and `ERROR_INVALID_FUNCTION`.** Leaves access denied and
  cross-volume links as raw errors, where the TypeScript, through libuv, gave the hard-link message.
- **`os.FindProcess` plus `Signal(0)`.** On Windows Go's `Signal` supports only `Kill`, so it
  cannot test existence; and `golang.org/x/sys/windows` is not allowed.
