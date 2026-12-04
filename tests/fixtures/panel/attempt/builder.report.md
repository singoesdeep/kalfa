# Report: fix `add`

The function **subtracted** instead of *adding*. See [the spec](../docs/SPEC.md) and
[the issue](https://example.invalid/issues/1).

## Changes

- `src/util.ts`: return the sum
  - with a comment
  - and nothing else
- `tests/util.test.ts`: a regression test

1. Ran the tests
2. Ran the build

> The reviewer asked for a test.
> It is there.

| File | Lines |
|:-----|------:|
| src/util.ts | 2 |
| tests/util.test.ts | 2 |

```ts
export function add(a: number, b: number): number {
  return a + b;
}
```

<script>alert('x')</script>

A [bad link](javascript:alert(1)) and a [data link](data:text/html;base64,PGI+) stay text.
