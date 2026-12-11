// Tool-call transcripts (`*.jsonl`): one row per line, with the tool's name
// and a one-line summary. Pure: no DOM.
//
// Kalfa's own `builder.tools.jsonl` lines are `{ at, name, detail?, taskId, attempt }`.
// Vendor transcripts are summarised too: a claude stream-json line with
// `tool_use` content, a codex item with a command, or anything with a `type`.

const MAX_SUMMARY = 160;

const oneLine = (s) => {
  const flat = String(s).replace(/\s+/g, ' ').trim();
  return flat.length > MAX_SUMMARY ? `${flat.slice(0, MAX_SUMMARY - 1)}…` : flat;
};

/** The most telling argument of a tool's input. */
function inputSummary(input) {
  if (input === null || input === undefined) return '';
  if (typeof input !== 'object') return oneLine(input);
  for (const key of ['command', 'cmd', 'pattern', 'file_path', 'path', 'url', 'query', 'description', 'prompt']) {
    const v = input[key];
    if (typeof v === 'string' && v.trim()) return oneLine(v);
    if (Array.isArray(v) && v.length) return oneLine(v.join(' '));
  }
  const keys = Object.keys(input);
  return keys.length ? oneLine(keys.join(', ')) : '';
}

/** `{ name, summary }` for one parsed entry. */
export function summariseToolCall(entry) {
  if (entry === null || typeof entry !== 'object' || Array.isArray(entry)) return { name: 'value', summary: oneLine(JSON.stringify(entry)) };
  if (typeof entry.name === 'string' && entry.name) {
    const detail = typeof entry.detail === 'string' ? entry.detail : inputSummary(entry.input ?? entry.arguments);
    return { name: entry.name, summary: oneLine(detail) };
  }
  const content = entry.message && Array.isArray(entry.message.content) ? entry.message.content : null;
  const use = content?.find((c) => c && c.type === 'tool_use');
  if (use) return { name: String(use.name ?? 'tool'), summary: inputSummary(use.input) };
  const item = entry.item && typeof entry.item === 'object' ? entry.item : null;
  if (item && typeof item.command === 'string') return { name: String(item.type ?? 'command'), summary: oneLine(item.command) };
  if (typeof entry.type === 'string') {
    const text = content?.find((c) => c && c.type === 'text')?.text;
    return { name: entry.type, summary: text ? oneLine(text) : typeof entry.subtype === 'string' ? entry.subtype : '' };
  }
  return { name: 'entry', summary: inputSummary(entry) };
}

/**
 * Every non-blank line of a JSONL text as a row:
 * `{ line, ok, name, summary, json }` — `json` is the pretty-printed entry,
 * or the raw line when it does not parse (`ok: false`).
 */
export function parseToolLog(text) {
  const rows = [];
  String(text ?? '')
    .split(/\r?\n/)
    .forEach((raw, n) => {
      if (raw.trim() === '') return;
      let entry;
      try {
        entry = JSON.parse(raw);
      } catch {
        rows.push({ line: n + 1, ok: false, name: 'unreadable', summary: oneLine(raw), json: raw, at: null });
        return;
      }
      const { name, summary } = summariseToolCall(entry);
      const at = entry && typeof entry === 'object' && typeof entry.at === 'string' ? entry.at : null;
      rows.push({ line: n + 1, ok: true, name, summary, json: JSON.stringify(entry, null, 2), at });
    });
  return rows;
}

/** How many times each tool was called, most first. */
export function toolCounts(rows) {
  const counts = new Map();
  for (const r of rows) if (r.ok) counts.set(r.name, (counts.get(r.name) ?? 0) + 1);
  return [...counts.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
}
