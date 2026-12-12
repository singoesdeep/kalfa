// ANSI escape sequences in job output: SGR colour and weight become styled
// segments (rendered through token colours); every other sequence (cursor
// movement, erase, OSC titles and links) is stripped. Never shown raw.
// Stateful across chunks: a sequence split between two SSE events is held
// until the rest arrives, and the current style carries over. Pure: no DOM.

export const ANSI_COLORS = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white'];

const ESC = '\u001b';
const BEL = '\u0007';

const plainStyle = () => ({ fg: null, bg: null, bold: false, dim: false, italic: false, underline: false, bright: false });

/** Apply one SGR parameter list to a style; returns the new style. */
export function applySgr(style, params) {
  const s = { ...style };
  const codes = params.length === 0 ? [0] : params;
  for (let i = 0; i < codes.length; i += 1) {
    const c = codes[i];
    if (c === 0 || Number.isNaN(c)) Object.assign(s, plainStyle());
    else if (c === 1) s.bold = true;
    else if (c === 2) s.dim = true;
    else if (c === 3) s.italic = true;
    else if (c === 4) s.underline = true;
    else if (c === 22) {
      s.bold = false;
      s.dim = false;
    } else if (c === 23) s.italic = false;
    else if (c === 24) s.underline = false;
    else if (c >= 30 && c <= 37) {
      s.fg = ANSI_COLORS[c - 30];
      s.bright = false;
    } else if (c >= 90 && c <= 97) {
      s.fg = ANSI_COLORS[c - 90];
      s.bright = true;
    } else if (c === 39) {
      s.fg = null;
      s.bright = false;
    } else if (c >= 40 && c <= 47) s.bg = ANSI_COLORS[c - 40];
    else if (c >= 100 && c <= 107) s.bg = ANSI_COLORS[c - 100];
    else if (c === 49) s.bg = null;
    else if (c === 38 || c === 48) {
      // 256-colour and truecolour: not in the palette; consume the arguments and keep the default.
      const mode = codes[i + 1];
      i += mode === 5 ? 2 : mode === 2 ? 4 : 1;
    }
  }
  return s;
}

const sameStyle = (a, b) =>
  a.fg === b.fg && a.bg === b.bg && a.bold === b.bold && a.dim === b.dim && a.italic === b.italic && a.underline === b.underline && a.bright === b.bright;

/** Control characters other than newline and tab are dropped; CR is dropped (CRLF -> LF). */
const clean = (text) => text.replace(/[\u0000-\u0008\u000b-\u001a\u001c-\u001f\u007f\r]/g, '');

/**
 * Find the end of the escape sequence starting at `i` (text[i] === ESC).
 * Returns `{ end, sgr }` (end exclusive; sgr is the parameter list for an SGR
 * sequence, else null), or null when the sequence is incomplete.
 */
function scanEscape(text, i) {
  const next = text[i + 1];
  if (next === undefined) return null;
  if (next === '[') {
    let j = i + 2;
    while (j < text.length) {
      const code = text.charCodeAt(j);
      if (code >= 0x40 && code <= 0x7e) {
        const body = text.slice(i + 2, j);
        if (text[j] === 'm' && /^[\d;]*$/.test(body)) {
          return { end: j + 1, sgr: body === '' ? [] : body.split(';').map((p) => (p === '' ? 0 : Number(p))) };
        }
        return { end: j + 1, sgr: null };
      }
      j += 1;
    }
    return null;
  }
  if (next === ']' || next === 'P' || next === '_' || next === '^') {
    // OSC / DCS / APC / PM: up to BEL or ESC \.
    for (let j = i + 2; j < text.length; j += 1) {
      if (text[j] === BEL) return { end: j + 1, sgr: null };
      if (text[j] === ESC) {
        if (text[j + 1] === undefined) return null;
        if (text[j + 1] === '\\') return { end: j + 2, sgr: null };
      }
    }
    return null;
  }
  if (next === '(' || next === ')' || next === '#') {
    return text[i + 2] === undefined ? null : { end: i + 3, sgr: null };
  }
  return { end: i + 2, sgr: null };
}

/** A parser that carries style and a split sequence from one chunk to the next. */
export function createAnsiParser() {
  let style = plainStyle();
  let pending = '';

  return {
    /** Parse a chunk into `[{ text, style }]` segments; adjacent same-style text is merged. */
    push(chunk) {
      const text = pending + String(chunk ?? '');
      pending = '';
      const segments = [];
      let buffer = '';
      const flush = () => {
        const out = clean(buffer);
        buffer = '';
        if (out === '') return;
        const last = segments[segments.length - 1];
        if (last && sameStyle(last.style, style)) last.text += out;
        else segments.push({ text: out, style: { ...style } });
      };
      let i = 0;
      while (i < text.length) {
        const at = text.indexOf(ESC, i);
        if (at === -1) {
          buffer += text.slice(i);
          break;
        }
        buffer += text.slice(i, at);
        const found = scanEscape(text, at);
        if (!found) {
          pending = text.slice(at);
          break;
        }
        if (found.sgr) {
          flush();
          style = applySgr(style, found.sgr);
        }
        i = found.end;
      }
      flush();
      return segments;
    },
    /** Anything held back at the end of the stream is not a complete sequence: drop it. */
    end() {
      pending = '';
      return [];
    },
  };
}

/** Text with every escape sequence removed (for copy-to-clipboard). */
export function stripAnsi(text) {
  return createAnsiParser()
    .push(text)
    .map((s) => s.text)
    .join('');
}
