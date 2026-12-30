# 0374. The source fetcher refuses what it cannot check or read, and keeps the body of what the cap left out

- **Status:** accepted
- **Task:** T4
- **Reversal cost:** moderate

## Context

R3 and the task give the limits, the host rules and the files of a snapshot.
They leave open what an international host name is compared as, whether the rules
for the first URL about user info hold for redirects, what a `MaxTotalBytes` of
0 means, what happens to a page in a compression nobody asked for, and what is
left of a source that does not fit.

## Decision

- The host rules are compared with the ASCII form of the host, the one the
  connection goes to. `net/http` maps `ｅvil.example.com` to `evil.example.com`
  while connecting, and globs are ASCII only, so comparing the name as written
  would let it past `web_deny`. `net/http` does not export the conversion and
  `golang.org/x/net` is no dependency, so for a non-ASCII host a throwaway
  transport is asked where it would connect to, with a dialer that never
  connects. A name it cannot convert is refused as invalid.
  This departs from the task, which says to compare `URL.Hostname()`: for an
  ASCII host the value is exactly that, and only a non-ASCII one is converted.
- Every check of the first URL, user info included, is made for each redirect
  target too.
- `MaxTotalBytes` is taken as it is: 0 leaves room for nothing. Only `Timeout`
  has a default. The caller passes `Policy.SnapshotByteCap()`.
- A response in `br`, `zstd`, `deflate`, or a gzip the transport did not undo,
  is a problem, not text.
- `Fetched.Body` is there whenever a whole page came, also when the cap left the
  source out, so it can go to the attempt's artifacts. `Snapshot.URL` is the URL
  of the source; the URL after redirects is in the header of the file only.
- The proxy of the environment is used, as `net/http` does by default.

## Consequences

- A deny rule cannot be passed by spelling the host differently. To name an
  international host in the policy one writes its `xn--` form, and the refusal
  shows that form.
- The conversion depends on the transport handing its dialer the converted name.
  A test covers it.
- A caller that forgets `MaxTotalBytes` gets no snapshots, and a problem that
  names the policy key, instead of no limit.
- Host names are checked, not addresses: a name that resolves to a private
  address is fetched, since the spec has no rule against it.

## Alternatives considered

- **Refusing every non-ASCII host**: simpler, but a rule the spec does not have.
- **Checking the host in the dialer**: with a proxy the dialer sees only the
  proxy.
- **0 as no limit**: a forgotten value would commit any amount.
