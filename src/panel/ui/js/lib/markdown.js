// A small markdown parser that produces a plain data tree. Pure: no DOM.
// A separate builder (js/markdown-view.js) turns the tree into nodes.
//
// parseMarkdown(text) -> { type: 'root', children: [block] }
//
// Blocks:
//   { type: 'heading', level: 1-6, children: [inline] }
//   { type: 'paragraph', children: [inline] }
//   { type: 'list', ordered, start, tight, items: [{ children: [block] }] }
//   { type: 'code', lang, text }
//   { type: 'blockquote', children: [block] }
//   { type: 'table', align: ['left' | 'center' | 'right' | null], head: [[inline]], rows: [[[inline]]] }
//   { type: 'rule' }
// Inlines:
//   { type: 'text', value }      raw HTML in the source arrives here, as text
//   { type: 'code', value }
//   { type: 'emphasis', children } / { type: 'strong', children }
//   { type: 'link', href, kind: 'external' | 'relative', children }
//   { type: 'break' }
//
// Links: only http:, https: and relative paths become link nodes. Anything
// else (javascript:, data:, vbscript:, a protocol-relative //host, ...) is
// kept as plain text, exactly as it was written.

const FENCE = /^ {0,3}(`{3,}|~{3,})[ \t]*([^\s`]*)[^`]*$/;
const HEADING = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/;
const RULE = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/;
const QUOTE = /^ {0,3}> ?(.*)$/;
const ITEM = /^( {0,3})([-*+]|\d{1,9}[.)])([ \t]+(.*))?$/;
const TABLE_DELIM = /^ {0,3}\|?[ \t]*:?-+:?[ \t]*(\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$/;

const expandTabs = (line) => line.replace(/^\t+/, (t) => '    '.repeat(t.length));
const isBlank = (line) => /^[ \t]*$/.test(line);

/**
 * What a link target is allowed to be: 'external' (http/https), 'relative',
 * or null (refused). Whitespace and control characters are removed first,
 * as a browser would, so "java\tscript:" cannot slip through.
 */
export function linkKind(href) {
  const clean = cleanHref(href);
  if (clean === '') return null;
  if (clean.startsWith('//') || clean.startsWith('\\') || clean.startsWith('/\\')) return null;
  const scheme = clean.match(/^([a-z][a-z0-9+.-]*):/i);
  if (scheme) {
    const s = scheme[1].toLowerCase();
    return s === 'http' || s === 'https' ? 'external' : null;
  }
  return 'relative';
}

export function cleanHref(href) {
  // eslint-disable-next-line no-control-regex
  return String(href ?? '').replace(/[\u0000- \u007f]/g, '');
}

export function parseMarkdown(text) {
  const lines = String(text ?? '').split(/\r?\n/).map(expandTabs);
  return { type: 'root', children: parseBlocks(lines) };
}

function parseBlocks(lines) {
  const out = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (isBlank(line)) {
      i += 1;
      continue;
    }
    let m;
    if ((m = line.match(FENCE))) {
      const fence = m[1];
      const body = [];
      i += 1;
      const indent = line.match(/^ */)[0].length;
      while (i < lines.length) {
        const close = lines[i].match(/^ {0,3}(`{3,}|~{3,})[ \t]*$/);
        if (close && close[1][0] === fence[0] && close[1].length >= fence.length) {
          i += 1;
          break;
        }
        body.push(lines[i].replace(new RegExp(`^ {0,${indent}}`), ''));
        i += 1;
      }
      out.push({ type: 'code', lang: m[2] || null, text: body.join('\n') });
      continue;
    }
    if ((m = line.match(HEADING))) {
      out.push({ type: 'heading', level: m[1].length, children: parseInline(m[2] ?? '') });
      i += 1;
      continue;
    }
    if (RULE.test(line)) {
      out.push({ type: 'rule' });
      i += 1;
      continue;
    }
    if (QUOTE.test(line)) {
      const body = [];
      while (i < lines.length && !isBlank(lines[i])) {
        const q = lines[i].match(QUOTE);
        // A line without ">" continues the quote's paragraph (lazy continuation).
        body.push(q ? q[1] : lines[i]);
        i += 1;
      }
      out.push({ type: 'blockquote', children: parseBlocks(body) });
      continue;
    }
    if (ITEM.test(line)) {
      i = parseList(lines, i, out);
      continue;
    }
    if (isTableStart(lines, i)) {
      i = parseTable(lines, i, out);
      continue;
    }
    // Paragraph: until a blank line or the start of another block.
    const para = [line];
    i += 1;
    while (i < lines.length && !isBlank(lines[i]) && !startsBlock(lines, i)) {
      para.push(lines[i]);
      i += 1;
    }
    out.push({ type: 'paragraph', children: paragraphInline(para) });
  }
  return out;
}

function startsBlock(lines, i) {
  const line = lines[i];
  return FENCE.test(line) || HEADING.test(line) || RULE.test(line) || QUOTE.test(line) || ITEM.test(line) || isTableStart(lines, i);
}

/**
 * Lines of a paragraph, parsed as one inline run so emphasis, code and links
 * may span a soft line break: a soft break is a newline in text; two
 * trailing spaces or a backslash make a hard break. A hard break is carried
 * through the inline parse as a sentinel (a NUL, which the source cannot
 * hold: CommonMark replaces it with U+FFFD) and becomes a break node after.
 */
const HARD = '\u0000';

function paragraphInline(lines) {
  let src = '';
  lines.forEach((raw, n) => {
    const last = n === lines.length - 1;
    let line = raw.replace(/\u0000/g, '\uFFFD').replace(/^ {0,3}/, '');
    let hard = false;
    if (!last && / {2,}$/.test(line)) hard = true;
    if (!last && /\\$/.test(line)) {
      hard = true;
      line = line.slice(0, -1);
    }
    line = line.replace(/[ \t]+$/, '');
    src += line;
    if (!last) src += hard ? HARD : '\n';
  });
  return hardBreaks(parseInline(src));
}

/** Turn the hard-break sentinel back into break nodes; inside a code span it is a space. */
function hardBreaks(nodes) {
  const out = [];
  for (const n of nodes) {
    if (n.type === 'text') {
      n.value.split(HARD).forEach((part, i) => {
        if (i > 0) out.push({ type: 'break' });
        if (part) out.push({ type: 'text', value: part });
      });
    } else if (n.type === 'code') out.push({ ...n, value: n.value.split(HARD).join(' ') });
    else if (n.children) out.push({ ...n, children: hardBreaks(n.children) });
    else out.push(n);
  }
  return mergeText(out);
}

function markerInfo(line) {
  const m = line.match(ITEM);
  if (!m) return null;
  const ordered = /\d/.test(m[2]);
  const rest = m[4] ?? '';
  const spaces = m[3] ? m[3].length - rest.length : 1;
  // Content starts after the marker and its spaces (at most 4 counted; more is code in CommonMark, kept simple here).
  const width = m[1].length + m[2].length + Math.min(Math.max(spaces, 1), 4);
  return { ordered, delim: ordered ? m[2].slice(-1) : m[2], start: ordered ? Number(m[2].slice(0, -1)) : null, width, content: rest };
}

function parseList(lines, i, out) {
  const first = markerInfo(lines[i]);
  const list = { type: 'list', ordered: first.ordered, start: first.start, tight: true, items: [] };
  let sawBlank = false;
  while (i < lines.length) {
    const info = markerInfo(lines[i]);
    if (!info || info.ordered !== first.ordered || info.delim !== first.delim) break;
    if (sawBlank) list.tight = false;
    const body = [info.content];
    i += 1;
    let blankInside = false;
    while (i < lines.length) {
      const line = lines[i];
      if (isBlank(line)) {
        // A blank line stays in the item only if indented content follows.
        let j = i;
        while (j < lines.length && isBlank(lines[j])) j += 1;
        if (j < lines.length && indentOf(lines[j]) >= info.width) {
          for (let k = i; k < j; k += 1) body.push('');
          blankInside = true;
          i = j;
          continue;
        }
        break;
      }
      if (indentOf(line) >= info.width) {
        body.push(line.slice(info.width));
        i += 1;
        continue;
      }
      // A sibling item or another block ends this item; plain text continues it lazily.
      if (startsBlock(lines, i) || isBlank(body[body.length - 1])) break;
      body.push(line.trim());
      i += 1;
    }
    if (blankInside) list.tight = false;
    list.items.push({ children: parseBlocks(body) });
    // Blank lines between items.
    sawBlank = false;
    let j = i;
    while (j < lines.length && isBlank(lines[j])) j += 1;
    if (j > i && j < lines.length) {
      const next = markerInfo(lines[j]);
      if (next && next.ordered === first.ordered && next.delim === first.delim) {
        sawBlank = true;
        i = j;
      }
    }
  }
  out.push(list);
  return i;
}

const indentOf = (line) => line.match(/^ */)[0].length;

function splitRow(line) {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1);
  const cells = [];
  let cell = '';
  let inCode = false;
  for (let i = 0; i < s.length; i += 1) {
    const c = s[i];
    if (c === '\\' && s[i + 1] === '|') {
      cell += '|';
      i += 1;
      continue;
    }
    if (c === '`') inCode = !inCode;
    if (c === '|' && !inCode) {
      cells.push(cell.trim());
      cell = '';
      continue;
    }
    cell += c;
  }
  cells.push(cell.trim());
  return cells;
}

function isTableStart(lines, i) {
  const head = lines[i];
  const delim = lines[i + 1];
  if (head === undefined || delim === undefined || !head.includes('|') || !TABLE_DELIM.test(delim) || !delim.includes('-')) return false;
  return splitRow(head).length === splitRow(delim).length;
}

function parseTable(lines, i, out) {
  const head = splitRow(lines[i]);
  const align = splitRow(lines[i + 1]).map((d) => {
    const left = d.startsWith(':');
    const right = d.endsWith(':');
    return left && right ? 'center' : right ? 'right' : left ? 'left' : null;
  });
  i += 2;
  const rows = [];
  while (i < lines.length && !isBlank(lines[i]) && lines[i].includes('|')) {
    const cells = splitRow(lines[i]);
    const row = head.map((_, n) => parseInline(cells[n] ?? ''));
    rows.push(row);
    i += 1;
  }
  out.push({ type: 'table', align, head: head.map((c) => parseInline(c)), rows });
  return i;
}

// Inline parsing.

const PUNCT = /[!"#$%&'()*+,\-./:;<=>?@[\\\]^_`{|}~]/;

export function parseInline(src) {
  const out = [];
  let text = '';
  const flush = () => {
    if (text) out.push({ type: 'text', value: text });
    text = '';
  };
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    if (c === '\\' && i + 1 < src.length && PUNCT.test(src[i + 1])) {
      text += src[i + 1];
      i += 2;
      continue;
    }
    if (c === '`') {
      const run = src.slice(i).match(/^`+/)[0];
      const close = findCodeClose(src, i + run.length, run.length);
      if (close !== -1) {
        flush();
        let value = src.slice(i + run.length, close).replace(/\n/g, ' ');
        if (/^ .* $/.test(value) && value.trim() !== '') value = value.slice(1, -1);
        out.push({ type: 'code', value });
        i = close + run.length;
        continue;
      }
      text += run;
      i += run.length;
      continue;
    }
    if (c === '[') {
      const link = matchLink(src, i);
      if (link) {
        flush();
        const kind = linkKind(link.href);
        if (kind) out.push({ type: 'link', href: cleanHref(link.href), kind, children: parseInline(link.label) });
        else out.push({ type: 'text', value: src.slice(i, link.end) });
        i = link.end;
        continue;
      }
    }
    if (c === '<') {
      const auto = src.slice(i).match(/^<([a-z][a-z0-9+.-]{1,31}:[^\s<>]*)>/i);
      if (auto) {
        flush();
        const kind = linkKind(auto[1]);
        if (kind === 'external') out.push({ type: 'link', href: cleanHref(auto[1]), kind, children: [{ type: 'text', value: auto[1] }] });
        else out.push({ type: 'text', value: auto[0] });
        i += auto[0].length;
        continue;
      }
    }
    if (c === '*' || c === '_') {
      const em = matchEmphasis(src, i);
      if (em) {
        flush();
        out.push({ type: em.strong ? 'strong' : 'emphasis', children: parseInline(em.inner) });
        i = em.end;
        continue;
      }
      const run = src.slice(i).match(c === '*' ? /^\*+/ : /^_+/)[0];
      text += run;
      i += run.length;
      continue;
    }
    text += c;
    i += 1;
  }
  flush();
  return mergeText(out);
}

function findCodeClose(src, from, len) {
  let i = from;
  while (i < src.length) {
    const j = src.indexOf('`', i);
    if (j === -1) return -1;
    const run = src.slice(j).match(/^`+/)[0];
    if (run.length === len) return j;
    i = j + run.length;
  }
  return -1;
}

/** [label](href "title") starting at `i`; null when it is not a complete link. */
function matchLink(src, i) {
  let depth = 0;
  let j = i;
  for (; j < src.length; j += 1) {
    const c = src[j];
    if (c === '\\') {
      j += 1;
      continue;
    }
    if (c === '`') {
      const run = src.slice(j).match(/^`+/)[0];
      const close = findCodeClose(src, j + run.length, run.length);
      if (close !== -1) j = close + run.length - 1;
      continue;
    }
    if (c === '[') depth += 1;
    if (c === ']') {
      depth -= 1;
      if (depth === 0) break;
    }
  }
  if (j >= src.length || src[j + 1] !== '(') return null;
  const label = src.slice(i + 1, j);
  // The destination: <...> or text with balanced parentheses, then an optional title.
  let k = j + 2;
  while (isSpace(src[k])) k += 1;
  let href = '';
  if (src[k] === '<') {
    const close = src.indexOf('>', k);
    if (close === -1) return null;
    href = src.slice(k + 1, close);
    k = close + 1;
  } else {
    let parens = 0;
    const startK = k;
    for (; k < src.length; k += 1) {
      const c = src[k];
      if (c === '\\') {
        k += 1;
        continue;
      }
      if (c === '(') parens += 1;
      else if (c === ')') {
        if (parens === 0) break;
        parens -= 1;
      } else if (isSpace(c) && parens === 0) break;
    }
    href = src.slice(startK, k);
  }
  while (isSpace(src[k])) k += 1;
  if (src[k] === '"' || src[k] === "'") {
    const close = src.indexOf(src[k], k + 1);
    if (close === -1) return null;
    k = close + 1;
    while (isSpace(src[k])) k += 1;
  }
  if (src[k] !== ')') return null;
  return { label, href, end: k + 1 };
}

/** **strong**, __strong__, *em*, _em_ at `i`. Underscores do not open or close inside a word. */
/** Whitespace for delimiters and link destinations: a paragraph's line breaks, the hard-break sentinel included. */
const isSpace = (c) => c !== undefined && (c === HARD || /\s/.test(c));

function matchEmphasis(src, i) {
  const c = src[i];
  const double = src[i + 1] === c;
  for (const strong of double ? [true, false] : [false]) {
    const delim = strong ? c + c : c;
    const after = src[i + delim.length];
    if (after === undefined || isSpace(after)) continue;
    if (c === '_' && i > 0 && /[A-Za-z0-9]/.test(src[i - 1])) continue;
    let j = i + delim.length + 1;
    while (j <= src.length - delim.length) {
      const at = src.indexOf(delim, j);
      if (at === -1) break;
      const before = src[at - 1];
      const next = src[at + delim.length];
      const okClose = !isSpace(before) && (c !== '_' || next === undefined || !/[A-Za-z0-9]/.test(next));
      // A single delimiter must not be half of a double one.
      const single = strong || (src[at + 1] !== c && src[at - 1] !== c);
      if (okClose && single) return { strong, inner: src.slice(i + delim.length, at), end: at + delim.length };
      j = at + 1;
    }
  }
  return null;
}

function mergeText(nodes) {
  const out = [];
  for (const n of nodes) {
    const prev = out[out.length - 1];
    if (n.type === 'text' && prev && prev.type === 'text') prev.value += n.value;
    else out.push(n);
  }
  return out;
}

/** The plain text of a list of inline nodes (for titles and labels). */
export function inlineText(nodes) {
  return (nodes ?? []).map((n) => (n.type === 'text' || n.type === 'code' ? n.value : n.type === 'break' ? '\n' : inlineText(n.children))).join('');
}
