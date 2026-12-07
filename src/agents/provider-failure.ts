const missingCli = {
  id: 'missing-cli',
  kind: 'fatal',
  pattern: /\bspawn (?:claude|codex) ENOENT\b|(?:^|\s|['"])(?:claude|codex)(?:\.cmd)?['"]?:?\s*(?:is not recognized|command not found|not found)\b/i,
} as const;

export const PROVIDER_FAILURE_PATTERNS = [
  { id: 'authentication', kind: 'fatal', pattern: /failed to authenticate|auth(?:entication)?[ _-](?:failed|error|required)|oauth (?:session|token).*(?:expired|invalid)|invalid[ _-](?:credentials|(?:x-)?api[ _-]?key|grant)|(?:api[ _-]?key|access token|refresh token).*(?:invalid|expired|could not be refreshed|already used)|not logged in|please (?:run \/login|log in)|\bunauthorized\b/i },
  missingCli,
  { id: 'usage-limit', kind: 'transient', pattern: /(?:usage|session|weekly|daily)[ _-]limit|you(?:'ve| have) hit your limit|(?:insufficient_quota|quota exceeded|exceeded your current quota)/i },
  { id: 'rate-limit', kind: 'transient', pattern: /rate[ _-]?limit(?:ed|ing|s|_error)?|too many requests/i },
  { id: 'overload', kind: 'transient', pattern: /\boverloaded(?:_error)?\b|server (?:is )?at capacity/i },
  { id: 'api-status', kind: 'transient', pattern: /(?:\b(?:API Error|HTTP(?:\/\d(?:\.\d)?)?(?: error)?|(?:unexpected )?status(?: code)?|server error)\s*[:=]?\s*(?:429|5\d{2})\b)|(?:^\s*(?:429|5\d{2})\s+(?:Too Many Requests|Internal Server Error|Bad Gateway|Service Unavailable|Gateway Timeout)\b)/i },
  { id: 'network', kind: 'transient', pattern: /\b(?:ECONNRESET|ECONNREFUSED|ECONNABORTED|ETIMEDOUT|ENOTFOUND|EAI_AGAIN|ERR_NETWORK|UND_ERR_CONNECT_TIMEOUT)\b|network[ _-](?:error|failure|connection lost)|connection (?:error|reset|refused|timed out|closed)|stream disconnected|(?:error sending|failed to send) request|unable to connect to (?:API|Anthropic|OpenAI)/i },
] as const;

export interface ProviderFailure {
  kind: (typeof PROVIDER_FAILURE_PATTERNS)[number]['kind'];
  message: string;
}

export const PROVIDER_UNAVAILABLE_PREFIX = 'provider unavailable: ';

export function missingProviderCli(message: string): ProviderFailure | undefined {
  if (missingCli.pattern.test(message)) return { kind: missingCli.kind, message };
  return undefined;
}

export function classifyProviderFailure(...messages: unknown[]): ProviderFailure | undefined {
  const candidates = messages.filter((value): value is string => typeof value === 'string' && value.trim() !== '');
  for (const { kind, pattern } of PROVIDER_FAILURE_PATTERNS) {
    const message = candidates.find((candidate) => pattern.test(candidate));
    if (message !== undefined) return { kind, message };
  }
  return undefined;
}

export function firstLine(message: string): string {
  return message.trim().split(/\r\n|\n|\r/, 1)[0]!;
}

export function codexProviderFailure(stdout: string, stderr: string): ProviderFailure | undefined {
  const errors: string[] = [];
  for (const line of stdout.split('\n')) {
    try {
      const event = JSON.parse(line);
      if (event?.type === 'turn.completed') return undefined;
      if (event?.type === 'error' || event?.type === 'turn.failed') {
        const message = event.error?.message ?? event.message ?? event.error;
        if (typeof message === 'string') errors.push(message);
      }
    } catch {
      // Only error events carry provider diagnostics. Agent messages can quote them.
    }
  }
  // Same order as classifyProviderFailure: pattern first, then JSONL events before stderr.
  for (const { kind, pattern } of PROVIDER_FAILURE_PATTERNS) {
    const event = errors.find((message) => pattern.test(message));
    if (event !== undefined) return { kind, message: event };
    // `m`: a line-anchored alternative (a bare `503 Service Unavailable`) matches on any stderr line.
    const lines = new RegExp(pattern.source, `${pattern.flags}m`);
    if (lines.test(stderr)) return { kind, message: fromMatchingLine(stderr, lines) };
  }
  return undefined;
}

/**
 * stderr interleaves unrelated output (e.g. `Reconnecting...`) with the
 * diagnostic. Start at the line where the pattern's match begins, even when the
 * match wraps onto later lines, and keep the lines after it, which carry reset hints.
 */
function fromMatchingLine(stderr: string, pattern: RegExp): string {
  const match = pattern.exec(stderr);
  if (match === null) return stderr;
  const start = Math.max(stderr.lastIndexOf('\n', match.index), stderr.lastIndexOf('\r', match.index)) + 1;
  return stderr.slice(start).trim();
}

const MINUTE = 60_000;

/** Reset hints emitted by the CLIs, including Claude's wall-clock time with an IANA zone. */
export function providerResetAt(message: string, now: number): number | undefined {
  const relative = /\b(?:resets? in|retry (?:in|after)) (\d+(?:\.\d+)?)\s*(seconds?|minutes?|hours?|[smh])\b/i.exec(message);
  if (relative) {
    const unit = relative[2]![0]!.toLowerCase();
    return now + Number(relative[1]) * (unit === 'h' ? 60 * MINUTE : unit === 'm' ? MINUTE : 1000);
  }
  const hint = /\b(?:resets?\s+(?:(?:at|on)\s+)?|(?:retry|try again) at\s+)([^\r\n]+)/i.exec(message)?.[1];
  if (!hint) return undefined;
  const iso = /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2}|(?![\w:+-]|\.\d))/i.exec(hint);
  if (iso) return Date.parse(iso[0].replace(' ', 'T'));
  // Claude: "resets 5pm (America/Los_Angeles)" or "resets Dec 6, 5pm (UTC)".
  const clock = /^(?:([A-Za-z]{3}) (\d{1,2}),?\s+)?(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\b(?:\s*\(([^)]+)\)|\s+(UTC|GMT)\b)?/i.exec(hint);
  if (!clock) return undefined;
  const [, monthName, dayText, hourText, minuteText, meridiem, zone, utc] = clock;
  const hour = Number(hourText);
  const minute = Number(minuteText ?? 0);
  if (minute > 59 || hour > 23 || (meridiem && (hour < 1 || hour > 12))) return undefined;
  const targetHour = meridiem ? hour % 12 + (meridiem.toLowerCase() === 'pm' ? 12 : 0) : hour;
  try {
    const format = new Intl.DateTimeFormat('en-GB', {
      timeZone: zone ?? utc, year: 'numeric', month: 'numeric', day: 'numeric',
      hour: 'numeric', minute: 'numeric', hourCycle: 'h23',
    });
    const wallTime = (time: number): number => {
      const parts = Object.fromEntries(format.formatToParts(time).map(({ type, value }) => [type, Number(value)]));
      return Date.UTC(parts['year']!, parts['month']! - 1, parts['day']!, parts['hour']!, parts['minute']!);
    };
    const today = new Date(wallTime(now));
    const month = monthName ? 'jan feb mar apr may jun jul aug sep oct nov dec'.split(' ').indexOf(monthName.toLowerCase()) : today.getUTCMonth();
    if (month < 0) return undefined;
    let target = Date.UTC(today.getUTCFullYear(), month, Number(dayText ?? today.getUTCDate()), targetHour, minute);
    if (!dayText && target < wallTime(now)) target += 24 * 60 * MINUTE;
    let actual = target + (target - wallTime(target));
    actual += target - wallTime(actual);
    return actual;
  } catch {
    // Unknown time zone. Fall back to the ordinary retry schedule.
    return undefined;
  }
}
