# 0371. An empty `web_allow` or `web_deny` is the same as an absent one

- **Status:** accepted
- **Task:** T1
- **Reversal cost:** moderate

## Context

`policy.web_allow` and `policy.web_deny` are optional lists of host globs.
The task says they default to none and are left out of the marshalled config
when unset, but not what `web_allow: []` means: no limit, or no host at all.
The repository has both conventions: a gate's `outputs` treats empty as absent
(ADR 0335), an agent's `capabilities` does not (ADR 0342).

## Decision

Both lists are slices with `omitempty`. Empty and absent mean the same: the list
has no entries and sets no limit. `policy.web` is the only switch that turns the
web off. The guide says so.

## Consequences

- Code that applies the lists tests `len`, never nil, and a config that is
  written out and read back keeps its meaning.
- Someone who writes `web_allow: []` to mean "no host" gets no limit instead.
  With `web: true` beside it that is an unlikely thing to want, but it fails
  open.
- Nothing reads the lists yet. Giving `[]` a meaning of its own later would
  change what existing configs do.

## Alternatives considered

- **`omitzero`, with `[]` allowing no host**: a second way to say `web: false`,
  and one that would fail each research task late instead of at validation.
- **Rejecting an empty list**: breaks a config whose entries were all commented
  out or removed.
