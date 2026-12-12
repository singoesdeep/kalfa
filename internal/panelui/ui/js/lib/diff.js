// A unified-diff parser for `diff.patch` (git's format). Pure: no DOM.
//
// parseDiff(text) -> { files: [file] }
//   file:  { oldPath, newPath, path, status, binary, added, removed, similarity, hunks: [hunk] }
//          status is 'modified' | 'added' | 'deleted' | 'renamed' | 'copied'
//   hunk:  { header, oldStart, oldLines, newStart, newLines, section, lines: [line] }
//   line:  { type: 'add' | 'del' | 'context', text, oldNo, newNo, noNewline }
//          `oldNo` is null on an added line, `newNo` null on a removed one.
//          `noNewline` marks the line "\ No newline at end of file" follows.
//
// Hunk bodies are consumed by the counts in their @@ header, so a removed
// line that starts "-- " is never mistaken for a file header.

const HUNK = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@ ?(.*)$/;
const GIT_HEADER = /^diff --git (.+)$/;

/** Unquote a git path: "a/sp ace\tx" with C escapes, or a bare path. */
export function unquotePath(raw) {
  const s = String(raw ?? '').trim();
  if (!(s.startsWith('"') && s.endsWith('"') && s.length >= 2)) return s;
  const body = s.slice(1, -1);
  const bytes = [];
  const escapes = { n: 10, t: 9, r: 13, '"': 34, '\\': 92, a: 7, b: 8, f: 12, v: 11 };
  for (let i = 0; i < body.length; i += 1) {
    const c = body[i];
    if (c === '\\' && i + 1 < body.length) {
      const next = body[i + 1];
      if (/[0-7]/.test(next)) {
        const oct = body.slice(i + 1, i + 4).match(/^[0-7]{1,3}/)[0];
        bytes.push(parseInt(oct, 8));
        i += oct.length;
        continue;
      }
      if (next in escapes) {
        bytes.push(escapes[next]);
        i += 1;
        continue;
      }
    }
    for (const b of new TextEncoder().encode(c)) bytes.push(b);
  }
  return new TextDecoder().decode(new Uint8Array(bytes));
}

/** Strip git's a/ or b/ prefix; /dev/null stays null. */
function stripPrefix(path) {
  if (path === '/dev/null') return null;
  return path.replace(/^[ab]\//, '');
}

/** A path from a ---/+++ line, which may carry a trailing tab and timestamp. */
function headerPath(rest) {
  const raw = rest.startsWith('"') ? rest : rest.split('\t')[0];
  return stripPrefix(unquotePath(raw));
}

/** The two paths of `diff --git a/x b/x`, when unambiguous. */
function gitHeaderPaths(rest) {
  if (rest.startsWith('"')) {
    const m = rest.match(/^("(?:[^"\\]|\\.)*") ("(?:[^"\\]|\\.)*"|\S.*)$/);
    if (m) return [stripPrefix(unquotePath(m[1])), stripPrefix(unquotePath(m[2]))];
  }
  // a/<p> b/<p>: with spaces in the path, split where both halves match.
  const half = (rest.length - 1) / 2;
  if (Number.isInteger(half) && rest[half] === ' ') {
    const a = rest.slice(0, half);
    const b = rest.slice(half + 1);
    if (a.slice(2) === b.slice(2)) return [stripPrefix(a), stripPrefix(b)];
  }
  const m = rest.match(/^(a\/\S+) (b\/\S+)$/);
  if (m) return [stripPrefix(m[1]), stripPrefix(m[2])];
  return [null, null];
}

function newFile() {
  return { oldPath: null, newPath: null, path: '', status: 'modified', binary: false, added: 0, removed: 0, similarity: null, hunks: [] };
}

function finish(file) {
  if (file.oldPath === null && file.newPath !== null && file.status === 'modified') file.status = 'added';
  if (file.newPath === null && file.oldPath !== null && file.status === 'modified') file.status = 'deleted';
  file.path = file.newPath ?? file.oldPath ?? '';
  return file;
}

export function parseDiff(text) {
  const lines = String(text ?? '').split(/\r?\n/);
  if (lines.length && lines[lines.length - 1] === '') lines.pop();
  const files = [];
  let file = null;
  let i = 0;

  const start = () => {
    if (file) files.push(finish(file));
    file = newFile();
  };

  while (i < lines.length) {
    const line = lines[i];
    const git = line.match(GIT_HEADER);
    if (git) {
      start();
      const [a, b] = gitHeaderPaths(git[1]);
      file.oldPath = a;
      file.newPath = b;
      i += 1;
      continue;
    }
    if (line.startsWith('--- ') && i + 1 < lines.length && lines[i + 1].startsWith('+++ ')) {
      // A plain (non-git) diff starts at its ---/+++ pair.
      if (!file || file.hunks.length) start();
      file.oldPath = headerPath(line.slice(4));
      file.newPath = headerPath(lines[i + 1].slice(4));
      i += 2;
      continue;
    }
    if (!file) {
      i += 1;
      continue;
    }
    const hunk = line.match(HUNK);
    if (hunk) {
      i = readHunk(lines, i, hunk, file);
      continue;
    }
    let m;
    if (line.startsWith('new file mode')) {
      file.status = 'added';
      file.oldPath = null;
    } else if (line.startsWith('deleted file mode')) {
      file.status = 'deleted';
      file.newPath = null;
    } else if ((m = line.match(/^rename from (.+)$/))) {
      file.status = 'renamed';
      file.oldPath = unquotePath(m[1]);
    } else if ((m = line.match(/^rename to (.+)$/))) {
      file.status = 'renamed';
      file.newPath = unquotePath(m[1]);
    } else if ((m = line.match(/^copy from (.+)$/))) {
      file.status = 'copied';
      file.oldPath = unquotePath(m[1]);
    } else if ((m = line.match(/^copy to (.+)$/))) {
      file.status = 'copied';
      file.newPath = unquotePath(m[1]);
    } else if ((m = line.match(/^similarity index (\d+)%$/))) {
      file.similarity = Number(m[1]);
    } else if (/^Binary files .* differ$/.test(line) || line === 'GIT binary patch') {
      file.binary = true;
    }
    i += 1;
  }
  if (file) files.push(finish(file));
  return { files };
}

function readHunk(lines, at, m, file) {
  const oldStart = Number(m[1]);
  const oldLines = m[2] === undefined ? 1 : Number(m[2]);
  const newStart = Number(m[3]);
  const newLines = m[4] === undefined ? 1 : Number(m[4]);
  const hunk = { header: lines[at], oldStart, oldLines, newStart, newLines, section: m[5] ?? '', lines: [] };
  file.hunks.push(hunk);
  let oldNo = oldStart;
  let newNo = newStart;
  let oldLeft = oldLines;
  let newLeft = newLines;
  let i = at + 1;
  while (i < lines.length) {
    const line = lines[i];
    if (line.startsWith('\\')) {
      // "\ No newline at end of file": belongs to the line before; counts toward neither side.
      const last = hunk.lines[hunk.lines.length - 1];
      if (last) last.noNewline = true;
      i += 1;
      continue;
    }
    if (oldLeft <= 0 && newLeft <= 0) break;
    const sign = line[0];
    const body = line.slice(1);
    if (sign === '+' && newLeft > 0) {
      hunk.lines.push({ type: 'add', text: body, oldNo: null, newNo, noNewline: false });
      newNo += 1;
      newLeft -= 1;
      file.added += 1;
    } else if (sign === '-' && oldLeft > 0) {
      hunk.lines.push({ type: 'del', text: body, oldNo, newNo: null, noNewline: false });
      oldNo += 1;
      oldLeft -= 1;
      file.removed += 1;
    } else if ((sign === ' ' || line === '') && oldLeft > 0 && newLeft > 0) {
      // An empty line is a context line whose leading space was trimmed.
      hunk.lines.push({ type: 'context', text: body, oldNo, newNo, noNewline: false });
      oldNo += 1;
      newNo += 1;
      oldLeft -= 1;
      newLeft -= 1;
    } else {
      break;
    }
    i += 1;
  }
  return i;
}

/** Totals over every file of a parsed diff. */
export function diffTotals(parsed) {
  return parsed.files.reduce((t, f) => ({ files: t.files + 1, added: t.added + f.added, removed: t.removed + f.removed }), { files: 0, added: 0, removed: 0 });
}
