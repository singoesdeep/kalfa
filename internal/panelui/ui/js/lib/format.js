// Formatting for durations, cost and time. Pure: every clock and zone is an argument.

/** 950 -> "950ms", 12_400 -> "12s", 754_000 -> "12m 34s", 7_380_000 -> "2h 3m". */
export function formatDuration(ms) {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) return '—';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const totalSeconds = Math.floor(ms / 1000);
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  if (hours === 0) return `${minutes}m ${String(seconds).padStart(2, '0')}s`;
  if (hours < 24) return `${hours}h ${String(minutes).padStart(2, '0')}m`;
  const days = Math.floor(hours / 24);
  return `${days}d ${hours % 24}h`;
}

/** Elapsed between an ISO start and `now` (ms), or to `end` when given. */
export function formatElapsed(startIso, nowMs, endIso) {
  const start = Date.parse(startIso);
  if (Number.isNaN(start)) return '—';
  const end = endIso ? Date.parse(endIso) : nowMs;
  if (Number.isNaN(end)) return '—';
  return formatDuration(Math.max(0, end - start));
}

/**
 * Dollars: "$0.00", "$1.24", "$1,204.50". `estimated` prefixes "~";
 * `incomplete` (some invocation's cost was unknown) suffixes "+": it is a floor.
 */
export function formatCost(usd, opts = {}) {
  if (typeof usd !== 'number' || !Number.isFinite(usd)) return '—';
  const fixed = Math.abs(usd) < 0.01 && usd !== 0 ? usd.toFixed(3) : usd.toFixed(2);
  const [whole, frac] = fixed.split('.');
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  return `${opts.estimated ? '~' : ''}$${grouped}.${frac}${opts.incomplete ? '+' : ''}`;
}

const pad = (n) => String(n).padStart(2, '0');

/**
 * An ISO timestamp for display: "14:02" today, "Mon 3 Dec 14:02" otherwise,
 * in the given IANA zone (the browser's by default).
 */
export function formatTime(iso, nowMs, timeZone) {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return '—';
  const opts = { timeZone, hourCycle: 'h23' };
  const parts = (ms, extra) =>
    Object.fromEntries(
      new Intl.DateTimeFormat('en-GB', { ...opts, ...extra }).formatToParts(new Date(ms)).map((p) => [p.type, p.value]),
    );
  const day = (ms) => {
    const p = parts(ms, { year: 'numeric', month: '2-digit', day: '2-digit' });
    return `${p.year}-${p.month}-${p.day}`;
  };
  const clock = parts(t, { hour: '2-digit', minute: '2-digit' });
  const hm = `${pad(Number(clock.hour) % 24)}:${clock.minute}`;
  if (typeof nowMs === 'number' && day(t) === day(nowMs)) return hm;
  const d = parts(t, { weekday: 'short', day: 'numeric', month: 'short' });
  return `${d.weekday} ${d.day} ${d.month} ${hm}`;
}

/** A commit hash shortened to 8 characters, as `kalfa status` prints it. */
export function shortSha(sha) {
  return typeof sha === 'string' ? sha.slice(0, 8) : '';
}

/** "1 task" / "3 tasks". */
export function plural(n, one, many = `${one}s`) {
  return `${n} ${n === 1 ? one : many}`;
}

/** 512 -> "512 B", 2048 -> "2.0 KB", 5_400_000 -> "5.1 MB". */
export function formatBytes(n) {
  if (typeof n !== 'number' || !Number.isFinite(n) || n < 0) return '—';
  if (n < 1024) return `${n} B`;
  const units = ['KB', 'MB', 'GB'];
  let v = n / 1024;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u += 1;
  }
  return `${v.toFixed(1)} ${units[u]}`;
}
