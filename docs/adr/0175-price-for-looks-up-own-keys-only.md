# 0175. `PriceFor` looks up only the pricing tables' own keys, not `Object.prototype` names

- **Status:** accepted
- **Task:** T6
- **Reversal cost:** trivial

## Context
`priceFor` in `src/agents/provider.ts` returns
`pricing[key] ?? DEFAULT_PRICING[key]`. Both tables are plain JavaScript
objects, so the lookup also reaches `Object.prototype`. A model named
`constructor`, `toString` or `__proto__` with no row of its own makes
`priceFor` return a function or the prototype instead of `undefined`.
`estimateCostUsd` would then compute `NaN`. The ground rules say to port a
TypeScript bug as is, but a Go `map[string]config.Price` has no prototype, and
`PriceFor` returns `(config.Price, bool)`, which cannot hold a function.

## Decision
`PriceFor` uses ordinary map lookups. It checks the user's table first, then
`config.DefaultPricing`. The key is `*agent.Model` when `Model` is non-nil
(an empty string included, as `??` does), and `agent.Provider` otherwise.
A key that neither table holds returns `(config.Price{}, false)`, including
`constructor` and the other prototype names.

## Consequences
- A model named after an `Object.prototype` member has no price in Go, so its
  cost is unknown. In the TypeScript the cost would be `NaN`. No real model id
  has such a name, so no run can observe the difference.
- The rest of `priceFor`'s behaviour is unchanged. An unlisted model never
  borrows its provider's row, and the user's table wins over the built-in one.

## Alternatives considered
- **Reproduce the prototype lookup.** Go has no prototype to reach. Faking it
  would mean inventing a sentinel price that yields `NaN`, which adds code to
  preserve a defect nobody depends on.
