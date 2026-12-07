/**
 * Redaction for everything Kalfa writes down.
 *
 * The price of a transparent run is that Kalfa now persists whole subprocess
 * transcripts to disk — builder output, gate stdout, reviewer payloads. Those
 * are exactly the places a token leaks: a test that prints an env var, a curl
 * that echoes an Authorization header, a stack trace carrying a connection
 * string. Artifacts are meant to be read, attached to issues and pasted into
 * chat, so anything Kalfa writes is filtered on the way out.
 *
 * Two sources, both cheap:
 *
 *   - the values of this process's own secret-looking environment variables,
 *     which is what a leaking child most often echoes back
 *   - patterns for the well-known credential shapes, plus whatever the user
 *     configures
 *
 * This is a safety net, not a guarantee, and it is deliberately biased towards
 * over-redacting: a mangled log line costs a minute, a leaked key costs a day.
 */

/** Env var names whose values are assumed to be secret. */
const SECRET_NAME = /(KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL|AUTH|SESSION)/i;

/** Values too short or too common to redact without wrecking the output. */
const MIN_SECRET_LENGTH = 8;

/** Credential shapes worth catching even when they never touched the env. */
const BUILT_IN_PATTERNS: RegExp[] = [
  /sk-[A-Za-z0-9_-]{16,}/g, // OpenAI / Anthropic style
  /gh[pousr]_[A-Za-z0-9]{16,}/g, // GitHub
  /AKIA[0-9A-Z]{16}/g, // AWS access key id
  /xox[abposr]-[A-Za-z0-9-]{10,}/g, // Slack
  /eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/g, // JWT
  /-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----/g,
];

export interface RedactionResult {
  text: string;
  /** True when anything was replaced — recorded alongside the artifact. */
  redacted: boolean;
}

export class Redactor {
  private readonly literals: Array<{ value: string; label: string }>;
  private readonly patterns: RegExp[];

  /**
   * @param extraPatterns user-configured regular expressions, as source strings
   * @param env the environment to harvest secret values from
   */
  constructor(extraPatterns: string[] = [], env: NodeJS.ProcessEnv = process.env) {
    this.literals = Object.entries(env)
      .filter(([name, value]) => SECRET_NAME.test(name) && (value?.length ?? 0) >= MIN_SECRET_LENGTH)
      .map(([name, value]) => ({ value: value as string, label: name }))
      // Longest first, so a secret that contains another is masked whole.
      .sort((a, b) => b.value.length - a.value.length);

    this.patterns = [...BUILT_IN_PATTERNS];
    for (const source of extraPatterns) {
      try {
        this.patterns.push(new RegExp(source, 'g'));
      } catch {
        // An unusable pattern must not take the run down. It is reported by
        // `kalfa validate`, which is where a config mistake belongs.
      }
    }
  }

  redact(text: string): RedactionResult {
    if (!text) return { text, redacted: false };
    let out = text;

    for (const { value, label } of this.literals) {
      if (!out.includes(value)) continue;
      out = out.split(value).join(`[redacted:${label}]`);
    }
    for (const pattern of this.patterns) {
      pattern.lastIndex = 0;
      out = out.replace(pattern, '[redacted]');
    }

    return { text: out, redacted: out !== text };
  }

  /**
   * `redact`, plus the ranges of the original text that any replacement
   * covered. Substitutions run in sequence on already-substituted text, so a
   * later match may include an earlier placeholder: each placeholder stands
   * for the whole original range it replaced, and the reported ranges are
   * always offsets into `text`. The returned text equals `redact(text).text`.
   *
   * Only the journal needs this (ADR 0093). It costs two offsets per
   * character, so `redact` stays the path for transcripts.
   */
  redactWithCoverage(text: string): RedactionResult & { covered: Array<[number, number]> } {
    const covered: Array<[number, number]> = [];
    if (!text) return { text, redacted: false, covered };
    let out = text;
    // out[i] stands for text[from[i], to[i]).
    let from = Int32Array.from({ length: text.length }, (_, i) => i);
    let to = Int32Array.from({ length: text.length }, (_, i) => i + 1);

    const substitute = (matches: Array<{ index: number; length: number }>, marker: string): void => {
      if (matches.length === 0) return;
      const pieces: string[] = [];
      const nextFrom: number[] = [];
      const nextTo: number[] = [];
      let cursor = 0;
      for (const { index, length } of matches) {
        for (let i = cursor; i < index; i += 1) {
          nextFrom.push(from[i]!);
          nextTo.push(to[i]!);
        }
        pieces.push(out.slice(cursor, index));
        let start: number;
        let end: number;
        if (length > 0) {
          start = from[index]!;
          end = to[index]!;
          for (let i = index + 1; i < index + length; i += 1) {
            start = Math.min(start, from[i]!);
            end = Math.max(end, to[i]!);
          }
          covered.push([start, end]);
        } else {
          start = end = index < out.length ? from[index]! : text.length;
        }
        for (let i = 0; i < marker.length; i += 1) {
          nextFrom.push(start);
          nextTo.push(end);
        }
        pieces.push(marker);
        cursor = index + length;
      }
      for (let i = cursor; i < out.length; i += 1) {
        nextFrom.push(from[i]!);
        nextTo.push(to[i]!);
      }
      pieces.push(out.slice(cursor));
      out = pieces.join('');
      from = Int32Array.from(nextFrom);
      to = Int32Array.from(nextTo);
    };

    for (const { value, label } of this.literals) {
      const matches: Array<{ index: number; length: number }> = [];
      for (let at = out.indexOf(value); at !== -1; at = out.indexOf(value, at + value.length)) {
        matches.push({ index: at, length: value.length });
      }
      substitute(matches, `[redacted:${label}]`);
    }
    for (const pattern of this.patterns) {
      pattern.lastIndex = 0;
      const matches = [...out.matchAll(pattern)].map((m) => ({ index: m.index, length: m[0].length }));
      substitute(matches, '[redacted]');
    }

    return { text: out, redacted: out !== text, covered };
  }
}

/** Validate user-supplied patterns without building a Redactor. */
export function invalidPatterns(patterns: string[]): string[] {
  return patterns.filter((source) => {
    try {
      new RegExp(source, 'g');
      return false;
    } catch {
      return true;
    }
  });
}
