# 0245. The npm gate script lookup keeps the `in` operator's prototype-chain matches

- **Status:** accepted
- **Task:** T16
- **Reversal cost:** trivial

## Context
`buildGateChecks` in `src/doctor/doctor.ts` decides whether `npm run <script>`
names a script that exists, using
`typeof scripts === 'object' && scripts !== null && script in scripts`.
JavaScript's `in` operator walks the prototype chain. So a script named
`toString`, `constructor`, `valueOf` or `__proto__` counts as present when
`scripts` is a plain object, even though `package.json` does not define it.
`scripts` can also be an array, and then `in` matches index keys, `length`
and the `Array.prototype` methods. The script regex `^[A-Za-z0-9:._-]+$`
accepts all of these names. This is a TypeScript bug: doctor fails to warn
about a missing script with one of these names. The ground rules say to port
a bug as-is.

## Decision
`jsIn(key, value)` in `internal/doctor/run.go` ports `key in value` for a
value in `jsstr.Parse`'s form. The cases are:
- `*jsstr.Object`: an own key, or one of `Object.prototype`'s names
  (`constructor`, `hasOwnProperty`, `isPrototypeOf`, `propertyIsEnumerable`,
  `toLocaleString`, `toString`, `valueOf`, `__proto__`, `__defineGetter__`,
  `__defineSetter__`, `__lookupGetter__`, `__lookupSetter__`).
- `[]any`: a canonical index below the length, `length`, an
  `Array.prototype` method as of Node 20 (including `toReversed`, `toSorted`,
  `toSpliced` and `with`), or one of the `Object.prototype` names.
- Anything else, including absent and `null`: false. A `package.json` that
  is valid JSON but not an object therefore still gets the "has no script"
  warning, as the TypeScript does.

`jsIn`'s doc comment carries `// TODO(port): ADR 0245`.

## Consequences
Doctor's output matches the TypeScript, including the missed warning. The
`Array.prototype` list is tied to a Node version. An older Node would not
match `toReversed` and the others. That only matters for a `scripts` array
together with a script of that exact name.

## Alternatives considered
- Checking own keys only, which is the evident intent. Rejected under the
  ground rules: a bug fix belongs in the TypeScript first, with a test that
  pins it.
