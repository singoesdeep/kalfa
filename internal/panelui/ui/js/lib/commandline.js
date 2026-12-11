// The Commands view's model, built from the catalog `GET /api/commands`
// serves. No command is named here: every form, value and command line comes
// from the catalog's data. Mirrors `buildArgv` and `isDangerous` in
// src/panel/commands.ts (a test holds them to the same answers); the server
// still validates everything. Pure: no DOM.

/** One form per command: its fields in catalog order, the free-text argument last. */
export function buildFormModel(catalog) {
  const commands = Array.isArray(catalog?.commands) ? catalog.commands : Array.isArray(catalog) ? catalog : [];
  return commands.map((c) => ({
    id: c.id,
    // The command's words in argv: the catalog's path for a subcommand, else the id.
    path: Array.isArray(c.path) && c.path.length ? c.path.map(String) : [c.id],
    description: c.description ?? '',
    mutating: Boolean(c.mutating),
    acceptsInput: Boolean(c.acceptsInput),
    dangerous: c.dangerous ?? null,
    fields: [
      ...(c.options ?? []).map((o) => ({
        id: o.id,
        flag: o.flag,
        kind: o.kind,
        label: o.flag,
        help: o.help ?? '',
        default: o.default,
        dangerous: Boolean(o.dangerous),
        min: o.min,
        max: o.max,
        fractional: o.fractional,
        conflicts: o.conflicts ?? [],
        choices: o.choices ?? [],
        argument: false,
        required: false,
      })),
      ...(c.argument
        ? [{ id: c.argument.id, flag: null, kind: 'text', label: c.argument.id, help: c.argument.help ?? '', argument: true, required: Boolean(c.argument.required), dangerous: false, choices: [] }]
        : []),
    ],
    source: c,
  }));
}

/**
 * Typed values from what the form holds: booleans as booleans, numbers as
 * numbers, empty strings left out. `raw` maps field id -> string | boolean.
 * Returns `{ values, errors }`, errors keyed by field id.
 */
export function collectValues(form, raw) {
  const values = {};
  const errors = {};
  for (const f of form.fields) {
    const v = raw?.[f.id];
    if (f.kind === 'boolean') {
      if (v === true) values[f.id] = true;
      continue;
    }
    if (v === undefined || v === null || v === '' || v === false) continue;
    const text = String(v);
    if (f.kind === 'number') {
      const syntax = f.fractional ? /^-?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i : /^-?\d+$/;
      const n = Number(text.trim());
      if (!syntax.test(text.trim()) || !Number.isFinite(n)) {
        errors[f.id] = f.fractional ? 'a finite number' : 'a whole number';
        continue;
      }
      if ((f.min !== undefined && n < f.min) || (f.max !== undefined && n > f.max)) {
        errors[f.id] = `between ${f.min ?? '-∞'} and ${f.max ?? '∞'}`;
        continue;
      }
      values[f.id] = n;
      continue;
    }
    if (f.kind === 'enum' && !f.choices.includes(text)) {
      errors[f.id] = `one of ${f.choices.join(', ')}`;
      continue;
    }
    if (!f.argument && text.startsWith('-')) {
      errors[f.id] = "must not start with '-'";
      continue;
    }
    values[f.id] = text;
  }
  const arg = form.fields.find((f) => f.argument);
  if (arg && arg.required && values[arg.id] === undefined) errors[arg.id] = 'required';
  for (const f of form.fields) {
    if (values[f.id] === undefined) continue;
    for (const id of f.conflicts ?? []) {
      if (values[id] !== undefined) errors[id] = `omitted when ${f.flag} is set`;
    }
  }
  return { values, errors };
}

/** The argv after `kalfa`, as the server's `buildArgv` would make it from accepted values. */
export function commandArgv(form, values) {
  const argv = [...(form.path ?? [form.id])];
  for (const f of form.fields) {
    if (f.argument) continue;
    const v = values?.[f.id];
    if (v === undefined || v === null || v === '') continue;
    if (f.kind === 'boolean') {
      if (v === true) argv.push(f.flag);
    } else argv.push(f.flag, String(v));
  }
  const arg = form.fields.find((f) => f.argument);
  if (arg) {
    const v = values?.[arg.id];
    if (v !== undefined && v !== null && v !== '') argv.push('--', String(v));
  }
  return argv;
}

/** Quote one argv element for display the way a POSIX shell reader expects. */
export function quoteArg(arg) {
  if (/^[A-Za-z0-9_@%+=:,./-]+$/.test(arg)) return arg;
  return `'${arg.replace(/'/g, `'\\''`)}'`;
}

/** The exact command line that will run, for display: `kalfa run --dry-run`. */
export function commandLine(form, values) {
  return ['kalfa', ...commandArgv(form, values).map(quoteArg)].join(' ');
}

/** Whether the server will want `confirm: true` for these values. */
export function isDangerous(form, values) {
  const v = values ?? {};
  const d = form.dangerous;
  if (d === true) return true;
  if (d && typeof d === 'object' && v[d.unless] !== true) return true;
  return form.fields.some((f) => f.dangerous && v[f.id] === true);
}

/** Initial raw form state: every boolean false, every other field empty. */
export function emptyRaw(form) {
  return Object.fromEntries(form.fields.map((f) => [f.id, f.kind === 'boolean' ? false : '']));
}
