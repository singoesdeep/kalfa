import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DEFAULT_PRICING, type AgentConfig, type PriceConfig } from '../config/schema.js';
import type { AgentRun, CostQuality, ToolEvent } from '../types.js';
import { killTree, STDIO_DRAIN_MS } from '../process/kill-tree.js';
import { classifyProviderFailure, codexProviderFailure, missingProviderCli, type ProviderFailure } from './provider-failure.js';

/**
 * Both agents are driven as subprocesses rather than through an SDK.
 *
 * That is a deliberate trade: we give up streaming granularity and get a
 * uniform interface across vendors, no SDK version coupling, and reuse of
 * whatever credentials the user's CLIs already hold. Adding a third provider
 * means adding a case here, not a new dependency.
 *
 * Prompts always travel on stdin. Passing a multi-thousand-character prompt
 * through argv is a quoting minefield, doubly so on Windows where these
 * binaries are .cmd shims that require `shell: true`.
 */

export interface InvokeOptions {
  cwd: string;
  /** Appended after Kalfa's autonomy contract. */
  systemPrompt?: string;
  /**
   * Forces JSON output conforming to this schema — `--output-schema` for
   * codex, `--json-schema` for claude.
   */
  outputSchema?: unknown;
  /**
   * The most this one invocation may spend. claude gets it as
   * `--max-budget-usd`; codex is killed once its estimated cost passes it.
   * Omitted means no ceiling.
   */
  maxBudgetUsd?: number;
  /**
   * Claude Code permission rules to deny, e.g. `Bash(git push:*)`. Passed as
   * `permissions.deny` in a settings file, which holds even under
   * bypassPermissions. claude only; codex has no equivalent.
   */
  denyCommands?: string[];
  signal?: AbortSignal;
  /** The command line and pid, the moment the child exists. */
  onSpawn?: (info: { commandLine: string; pid?: number }) => void;
  /** Raw output as it arrives, for persisting and for `--verbose`. */
  onOutput?: (stream: 'stdout' | 'stderr', chunk: string) => void;
  /**
   * One tool call the agent made, when the vendor CLI reports them.
   *
   * This is the difference between "the builder has been running for nine
   * minutes" and "the builder is on its fourth `npm test`". Only the claude
   * provider can supply these today; see `toolEventsSupported`.
   */
  onToolEvent?: (event: ToolEvent) => void;
}

export interface SpawnResult {
  stdout: string;
  stderr: string;
  code: number | null;
  timedOut: boolean;
  /** Exactly what was spawned, so an operator can reproduce it by hand. */
  commandLine: string;
  pid?: number;
  /** ISO timestamp of the last byte the child produced, or undefined if none. */
  lastOutputAt?: string;
}

/**
 * Quote one argument for cmd.exe.
 *
 * Narrow by design: the arguments here are flags, model ids and paths that
 * Kalfa itself constructs. Windows forbids `"` in filenames, and none of the
 * flag values contain one, so wrapping in double quotes is sufficient. Prompts
 * never travel this way — they go on stdin precisely to avoid this problem.
 */
export function quoteForCmd(arg: string): string {
  if (!/[\s"^&|<>()%!]/.test(arg)) return arg;
  // Unchanged for everything that worked before: no embedded quote, so
  // wrapping is enough and cmd.exe sees the whole argument as quoted.
  if (!arg.includes('"')) return `"${arg}"`;

  /**
   * An argument with `"` in it — a JSON schema for `--json-schema` is the
   * case that needs this. Two parsers read it, and they disagree:
   *
   *  - the program's own argv parser (MSVCRT rules, which Node and the claude
   *    binary follow) wants `\"` for a literal quote, and a run of backslashes
   *    before a quote doubled;
   *  - cmd.exe knows nothing of backslashes and flips its "inside quotes"
   *    state on every `"`, so after an escaped quote it believes it is
   *    outside one, and `&`, `|`, `<`, `>` there would be live.
   *
   * So escape for the first, then walk the result tracking cmd's idea of the
   * quote state and caret-escape any metacharacter it would treat as live.
   * Not covered, and avoided by every caller: `%VAR%` (expanded by cmd even
   * inside quotes), and a `.cmd` shim, which re-parses the line once more.
   */
  const escaped = `"${arg.replace(/(\\*)"/g, '$1$1\\"').replace(/(\\+)$/, '$1$1')}"`;
  let out = '';
  let inQuotes = false;
  for (const ch of escaped) {
    if (ch === '"') inQuotes = !inQuotes;
    else if (!inQuotes && /[&|<>^()%!]/.test(ch)) out += '^';
    out += ch;
  }
  return out;
}

/**
 * What a finished `codex exec` amounts to.
 *
 * Pure, and separate from the invocation, because the interesting judgement is
 * here rather than in the plumbing: **the answer file is a completion signal,
 * not just a convenience.** `codex exec --output-last-message` writes the
 * agent's final message when the task is done, and a live run proved that is
 * not the same event as the process leaving. The reviewer finished one minute
 * in, wrote its findings to that file, and then never exited. Kalfa waited out
 * its entire timeout and was about to block a task whose review had passed —
 * with the review sitting on disk the whole time.
 *
 * So a timeout holding a written answer is a process that would not leave, not
 * a review that did not happen, and the run continues on what the agent
 * actually said. The forgiveness is deliberately narrow: only a timeout, and
 * only with a non-empty file. A non-zero exit is a different claim about what
 * happened, and stdout is a fallback that carries no evidence of finishing.
 */
export function codexOutcome(res: {
  /** Contents of --output-last-message, or undefined if it was never written. */
  answerFile?: string | undefined;
  stdout: string;
  code: number | null;
  timedOut: boolean;
  timeoutMs: number;
  stderr: string;
  /**
   * Set when Kalfa killed the process because its estimated cost passed the
   * budget it was given. Distinct from a timeout: the process was not stuck,
   * it was expensive.
   */
  budgetKill?: { estimateUsd: number; budgetUsd: number } | undefined;
}): {
  text: string;
  ok: boolean;
  lingered: boolean;
  budgetExceeded?: boolean;
  note?: string;
  error?: string;
} {
  const answer = res.answerFile?.trim() ?? '';
  const text = answer.length > 0 ? answer : res.stdout.trim();

  if (res.budgetKill) {
    // Usage arrives when a turn completes, so by the time the estimate can
    // pass the budget the answer is often already on disk and paid for.
    // Throwing it away would save nothing; using it costs nothing more.
    const what =
      `estimated cost ~$${res.budgetKill.estimateUsd.toFixed(4)} passed the ` +
      `remaining budget $${res.budgetKill.budgetUsd.toFixed(4)}`;
    return answer.length > 0
      ? { text, ok: true, lingered: false, budgetExceeded: true, note: `codex killed: ${what}; its written answer used` }
      : { text, ok: false, lingered: false, budgetExceeded: true, error: `codex killed: ${what}` };
  }

  const lingered = res.timedOut && answer.length > 0;
  const ok = lingered || (res.code === 0 && !res.timedOut);

  return {
    text,
    ok,
    lingered,
    // Salvaged, never silently. The work stands, but a CLI that has to be
    // killed every time costs the whole timeout on every task it does it on,
    // and that is a thing to go and fix rather than absorb quietly.
    ...(lingered
      ? {
          note:
            `codex produced its answer but did not exit; killed after ` +
            `${res.timeoutMs}ms and its written answer used`,
        }
      : {}),
    ...(ok
      ? {}
      : {
          error: res.timedOut
            ? `timed out after ${res.timeoutMs}ms`
            : `codex exited ${res.code}: ${res.stderr.trim().slice(-2000)}`,
        }),
  };
}

/** Thin promise wrapper over spawn, with a hard timeout and stdin prompt. */
export function runProcess(
  command: string,
  args: string[],
  input: string,
  opts: {
    cwd: string;
    timeoutMs: number;
    signal?: AbortSignal;
    /** Called per complete stdout line, for vendors that stream JSONL. */
    onLine?: (line: string) => void;
    onSpawn?: (info: { commandLine: string; pid?: number }) => void;
    onOutput?: (stream: 'stdout' | 'stderr', chunk: string) => void;
  },
): Promise<SpawnResult> {
  return new Promise((resolve, reject) => {
    // Windows needs a shell, because `claude` and `codex` are .cmd shims that
    // spawn cannot execute directly. But passing an args array WITH a shell
    // concatenates them unescaped — Node warns about it, and it is a real bug
    // here: the temp path handed to `--output-schema` contains the username,
    // so any user whose Windows account has a space in it would have had the
    // reviewer fail with a mangled path. Building the command line ourselves
    // puts the quoting under our control and silences the warning honestly,
    // rather than by suppressing it.
    const isWindows = process.platform === 'win32';
    // cmd.exe ends the command at a line break, silently: everything after it
    // — the rest of that argument and every flag behind it — never reaches
    // the program. That is how a multi-line system prompt once cost the
    // builder all of its later flags. Multi-line content goes in a file.
    if (isWindows && args.some((arg) => /[\r\n]/.test(arg))) {
      reject(new Error('refusing to pass a multi-line argument through cmd.exe — use a file'));
      return;
    }
    // The command is quoted like every argument. In production it is a bare
    // `claude` or `codex` off PATH, which quoting leaves alone — but an
    // absolute path to an interpreter under "C:\Program Files\" is a command
    // line cmd.exe splits at the space, and the process never starts.
    const commandLine = [command, ...args].map(quoteForCmd).join(' ');
    const child = isWindows
      ? spawn(commandLine, {
          cwd: opts.cwd,
          shell: true,
          stdio: ['pipe', 'pipe', 'pipe'],
        })
      : spawn(command, args, {
          cwd: opts.cwd,
          shell: false,
          stdio: ['pipe', 'pipe', 'pipe'],
        });

    opts.onSpawn?.({ commandLine, ...(child.pid !== undefined ? { pid: child.pid } : {}) });

    let stdout = '';
    let stderr = '';
    let timedOut = false;
    let settled = false;
    let lastOutputAt: string | undefined;

    let drain: NodeJS.Timeout | undefined;

    const timer = setTimeout(() => {
      timedOut = true;
      killTree(child);
    }, opts.timeoutMs);

    const onAbort = (): void => {
      killTree(child);
    };
    opts.signal?.addEventListener('abort', onAbort, { once: true });

    const finish = (fn: () => void): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (drain) clearTimeout(drain);
      opts.signal?.removeEventListener('abort', onAbort);
      fn();
    };

    // One decoder per stream, flushed at end: a multi-byte character split
    // across two chunks must not become two U+FFFD.
    child.stdout.setEncoding('utf8');
    child.stderr.setEncoding('utf8');

    let pending = '';
    child.stdout.on('data', (text: string) => {
      stdout += text;
      lastOutputAt = new Date().toISOString();
      opts.onOutput?.('stdout', text);
      if (!opts.onLine) return;
      pending += text;
      const lines = pending.split('\n');
      pending = lines.pop() ?? '';
      for (const line of lines) if (line.trim()) opts.onLine(line);
    });
    child.stderr.on('data', (text: string) => {
      stderr += text;
      lastOutputAt = new Date().toISOString();
      opts.onOutput?.('stderr', text);
    });

    const settleWith = (code: number | null): void =>
      finish(() => {
        // A vendor that never terminates its last line would otherwise have it
        // dropped, taking the result object with it.
        if (opts.onLine && pending.trim()) opts.onLine(pending);
        resolve({
          stdout,
          stderr,
          code,
          timedOut,
          commandLine,
          ...(child.pid !== undefined ? { pid: child.pid } : {}),
          ...(lastOutputAt ? { lastOutputAt } : {}),
        });
      });

    child.on('error', (err) => finish(() => reject(err)));

    /**
     * `close` is still the preferred settle — the process is gone and every
     * byte it wrote has arrived. It is no longer the only one.
     *
     * A grandchild that inherited the pipes keeps them open after the child
     * itself is gone, and `close` waits on the pipes, not the process. Live,
     * that meant a finished reviewer whose answer was already on disk while
     * the run sat in `review` indefinitely. So `exit` starts a bounded drain:
     * the usual `close` almost always wins the race and nothing changes, and
     * when it cannot come, the run continues with what it has instead of
     * stopping for good.
     */
    child.on('exit', (code) => {
      drain = setTimeout(() => settleWith(code), STDIO_DRAIN_MS);
    });
    child.on('close', (code) => settleWith(code));

    child.stdin.on('error', () => {
      // A process that exits before reading stdin (bad flags, auth failure)
      // gives us EPIPE. The close handler reports the real reason.
    });
    child.stdin.end(input, 'utf8');
  });
}

/** What a claude invocation needs beyond the agent's own config. */
export interface ClaudeArgExtras {
  /** A file holding the text for --append-system-prompt-file. */
  systemPromptFile?: string;
  /** Forces the final answer to this JSON schema; passed inline, minified. */
  jsonSchema?: unknown;
  /** A settings file — Kalfa uses it for permissions.deny. */
  settingsFile?: string;
  /** Hard spend limit for this one invocation. */
  maxBudgetUsd?: number;
}

/**
 * A budget as claude's `--max-budget-usd` should see it.
 *
 * Rounded down, never up: the remainder is a ceiling, and a figure rounded up
 * would hand the agent a fraction of a cent it was not given. Floored at a
 * hundredth of a cent so a nearly-spent budget is still a valid number rather
 * than zero, which the caller should not have invoked with anyway.
 */
export function formatBudget(usd: number): string {
  return String(Math.max(0.0001, Math.floor(usd * 10000) / 10000));
}

/** The settings document that carries the deny rules. */
export function denySettings(denyCommands: string[]): { permissions: { deny: string[] } } {
  return { permissions: { deny: [...denyCommands] } };
}

export function claudeArgs(agent: AgentConfig, extras: ClaudeArgExtras = {}): string[] {
  // stream-json, not json.
  //
  // Both formats end with the same result object, so nothing downstream had to
  // change — but the streaming form emits one line per turn on the way there,
  // and those lines carry the tool calls. Without them a builder is a black box
  // for the length of a task: the operator cannot tell editing from testing
  // from stalled. `--verbose` is not optional here; claude requires it with
  // stream-json under `-p`.
  const args = [
    '-p',
    '--output-format',
    'stream-json',
    '--verbose',
    '--permission-mode',
    agent.permission_mode,
  ];
  if (agent.model) args.push('--model', agent.model);
  if (agent.max_turns !== undefined) args.push('--max-turns', String(agent.max_turns));
  // A file, never the text itself. The contract is many lines long, and on
  // Windows cmd.exe ends the command line at the first line break — every
  // flag after the system prompt used to be silently dropped there.
  if (extras.systemPromptFile) args.push('--append-system-prompt-file', extras.systemPromptFile);
  // Inline, because --json-schema takes JSON and not a path (checked against
  // CLI 2.1.x: a path is rejected as "not valid JSON"). Minified, so it holds
  // no whitespace and no line breaks; quoteForCmd escapes its quotes.
  if (extras.jsonSchema !== undefined) args.push('--json-schema', JSON.stringify(extras.jsonSchema));
  if (extras.settingsFile) args.push('--settings', extras.settingsFile);
  if (extras.maxBudgetUsd !== undefined) args.push('--max-budget-usd', formatBudget(extras.maxBudgetUsd));
  if (agent.tools?.length) args.push('--tools', agent.tools.join(','));
  if (agent.strict_mcp_config) args.push('--strict-mcp-config');
  if (agent.allowed_tools?.length) args.push('--allowed-tools', ...agent.allowed_tools);
  if (agent.disallowed_tools?.length) args.push('--disallowed-tools', ...agent.disallowed_tools);
  for (const dir of agent.add_dirs) args.push('--add-dir', dir);
  if (agent.permission_mode === 'bypassPermissions') args.push('--dangerously-skip-permissions');
  return args;
}

export function codexArgs(agent: AgentConfig, schemaPath?: string): string[] {
  // `-` makes codex read the prompt from stdin. `--json` turns stdout into
  // JSONL events, which is where codex reports token usage; the answer still
  // comes from --output-last-message.
  const args = ['exec', '-', '--json', '--sandbox', agent.sandbox, '--skip-git-repo-check'];
  if (agent.model) args.push('--model', agent.model);
  if (schemaPath) args.push('--output-schema', schemaPath);
  for (const dir of agent.add_dirs) args.push('--add-dir', dir);
  return args;
}

/** Token counts as codex reports them. `input` includes `cachedInput`. */
export interface TokenUsage {
  input: number;
  cachedInput: number;
  output: number;
}

const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0);

function usageFrom(raw: unknown): TokenUsage | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const u = raw as Record<string, unknown>;
  if (u['input_tokens'] === undefined && u['output_tokens'] === undefined) return undefined;
  return {
    input: num(u['input_tokens']),
    cachedInput: num(u['cached_input_tokens']),
    // OpenAI usage counts reasoning inside output_tokens; reasoning_output_tokens
    // is a breakdown of it, so it is not added a second time.
    output: num(u['output_tokens']),
  };
}

/**
 * Running token total from a `codex exec --json` event stream.
 *
 * Tolerant on purpose, because the event format has changed between codex
 * releases and a parse failure here must cost an estimate, never a review:
 *
 *  - `{"type":"turn.completed","usage":{...}}` — current; per turn, summed.
 *  - `info.total_token_usage` under the event, `msg` or `payload` — older
 *    `token_count` events; already cumulative, so the latest one wins.
 *
 * Anything else, including a line that is not JSON, is ignored.
 */
export class CodexUsage {
  private turns: TokenUsage = { input: 0, cachedInput: 0, output: 0 };
  private cumulative: TokenUsage | undefined;
  /** True once any usage at all has been seen. */
  seen = false;

  add(line: string): void {
    let event: Record<string, unknown>;
    try {
      const parsed: unknown = JSON.parse(line);
      if (!parsed || typeof parsed !== 'object') return;
      event = parsed as Record<string, unknown>;
    } catch {
      return;
    }

    if (event['type'] === 'turn.completed') {
      const usage = usageFrom(event['usage']);
      if (usage) {
        this.turns = {
          input: this.turns.input + usage.input,
          cachedInput: this.turns.cachedInput + usage.cachedInput,
          output: this.turns.output + usage.output,
        };
        this.seen = true;
      }
      return;
    }

    for (const holder of [event, event['msg'], event['payload']]) {
      const info = (holder as { info?: { total_token_usage?: unknown } } | undefined)?.info;
      const usage = usageFrom(info?.total_token_usage);
      if (usage) {
        this.cumulative = usage;
        this.seen = true;
        return;
      }
    }
  }

  /** The larger of the two accountings, so neither format can under-count the other. */
  total(): TokenUsage {
    const c = this.cumulative;
    if (!c) return { ...this.turns };
    return {
      input: Math.max(c.input, this.turns.input),
      cachedInput: Math.max(c.cachedInput, this.turns.cachedInput),
      output: Math.max(c.output, this.turns.output),
    };
  }
}

/**
 * The price row for an agent, or undefined when there is none to trust.
 *
 * With a model set, only that model's row is used: pricing an unknown model at
 * the default model's rate would produce a confident wrong number. With no
 * model, the provider's row stands for "whatever the CLI defaults to". The
 * user's table is consulted before the built-in one.
 */
export function priceFor(
  agent: Pick<AgentConfig, 'provider' | 'model'>,
  pricing: Record<string, PriceConfig> = {},
): PriceConfig | undefined {
  const key = agent.model ?? agent.provider;
  return pricing[key] ?? DEFAULT_PRICING[key];
}

/** Dollars, from tokens and a per-million price row. An estimate, always. */
export function estimateCostUsd(usage: TokenUsage, price: PriceConfig): number {
  const cached = Math.min(usage.cachedInput, usage.input);
  const cachedRate = price.cached_input_per_mtok ?? price.input_per_mtok;
  return (
    ((usage.input - cached) * price.input_per_mtok +
      cached * cachedRate +
      usage.output * price.output_per_mtok) /
    1_000_000
  );
}

/**
 * The agent's final message out of a `codex exec --json` stream.
 *
 * Only a fallback: the answer normally comes from --output-last-message. With
 * --json, raw stdout is a JSONL event log, and handing that to the review
 * parser would be worse than handing it nothing.
 */
export function codexMessageFromJsonl(stdout: string): string | undefined {
  let text: string | undefined;
  for (const line of stdout.split('\n')) {
    if (!line.trim().startsWith('{')) continue;
    try {
      const event = JSON.parse(line) as { type?: string; item?: Record<string, unknown> };
      const item = event.item;
      if (
        event.type === 'item.completed' &&
        item &&
        (item['type'] === 'agent_message' || item['item_type'] === 'assistant_message') &&
        typeof item['text'] === 'string'
      ) {
        text = item['text'];
      }
    } catch {
      // Not an event; skip it.
    }
  }
  return text;
}

export interface ClaudeResult {
  providerFailure?: ProviderFailure;
  text: string;
  costUsd: number;
  sessionId?: string;
  /** SDK result subtype: 'success', 'error_max_turns', 'error_during_execution'. */
  subtype: string;
  /**
   * True when the run did not complete its work — including running out of
   * turns or context.
   *
   * This matters more than it looks. `claude -p` EXITS ZERO when it aborts
   * this way: the process ran fine, the task did not. Judging success by exit
   * code alone would mark a half-finished task complete, and if its gates
   * happened to pass, commit the partial work as done.
   */
  aborted: boolean;
  /** The run stopped at its --max-budget-usd. */
  budgetExceeded?: boolean;
}

/**
 * `claude -p --output-format json` returns one object with usage and cost.
 *
 * Under `--json-schema` the answer is in `structured_output`, as an object,
 * and that is preferred over `result`: `result` is the model's last text,
 * which may be prose around the JSON or empty. (Read from the 2.1.x CLI
 * itself: `result` falls back to the stringified structured output only when
 * the text is empty.) Stringified here so the review parser, which already
 * handles codex's JSON text, needs no second path.
 */
export function parseClaudeResult(stdout: string): ClaudeResult {
  try {
    const parsed = JSON.parse(stdout) as {
      result?: string;
      structured_output?: unknown;
      total_cost_usd?: number;
      session_id?: string;
      is_error?: boolean;
      terminal_reason?: string;
      errors?: unknown[];
      subtype?: string;
    };
    if (!isResultObject(parsed)) throw new Error('not a result object');
    const subtype = parsed.subtype ?? 'success';
    let providerFailure = parsed.is_error === true
      ? classifyProviderFailure(parsed.result, ...(Array.isArray(parsed.errors) ? parsed.errors : []), parsed.terminal_reason)
      : undefined;
    // A Claude terminal reason is a machine code for the associated result text.
    if (providerFailure && providerFailure.message === parsed.terminal_reason
      && typeof parsed.result === 'string' && parsed.result.trim() !== '') {
      providerFailure = { ...providerFailure, message: parsed.result };
    }
    const structured =
      parsed.structured_output !== undefined && parsed.structured_output !== null
        ? JSON.stringify(parsed.structured_output)
        : undefined;
    return {
      text: structured ?? parsed.result ?? '',
      costUsd: parsed.total_cost_usd ?? 0,
      ...(parsed.session_id ? { sessionId: parsed.session_id } : {}),
      subtype,
      aborted: parsed.is_error === true || subtype !== 'success',
      ...(providerFailure ? { providerFailure } : {}),
      ...(subtype === 'error_max_budget_usd' ? { budgetExceeded: true } : {}),
    };
  } catch {
    // Keep the raw text rather than losing the worker's output entirely — but
    // without a result object the run did not finish normally, so it is an
    // abort, and its cost (the 0 here) is not known.
    return { text: stdout.trim(), costUsd: 0, subtype: 'unparseable', aborted: true };
  }
}

/**
 * Whether a parsed value is a result object: the stream's `type: "result"`
 * line, or the legacy non-stream object, which has no `type` but carries at
 * least one result field (`result`, `structured_output`, `subtype`,
 * `is_error`, `total_cost_usd`). Any other stream event — a lone
 * `system/init`, an assistant message — is valid JSON but not a result, and
 * must not be read as a $0 success.
 */
function isResultObject(value: unknown): boolean {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const fields = value as Record<string, unknown>;
  if (fields['type'] === 'result') return true;
  return (
    fields['type'] === undefined &&
    ['result', 'structured_output', 'subtype', 'is_error', 'total_cost_usd'].some((key) => key in fields)
  );
}

/**
 * Pull the tool calls out of one `--output-format stream-json` line.
 *
 * Deliberately shallow: the name, and one line describing what it was pointed
 * at. Kalfa does not record the tool's own output here — that is the vendor's
 * transcript to keep, it can be enormous, and it is the most likely place for
 * repository content to leak into an artifact.
 *
 * Nothing here records model reasoning. Thinking blocks are skipped.
 */
export function toolEventsFromLine(line: string): ToolEvent[] {
  let parsed: unknown;
  try {
    parsed = JSON.parse(line);
  } catch {
    return [];
  }
  const message = (parsed as { type?: string; message?: { content?: unknown } })?.message;
  if ((parsed as { type?: string }).type !== 'assistant' || !Array.isArray(message?.content)) {
    return [];
  }

  const at = new Date().toISOString();
  return (message.content as Array<Record<string, unknown>>)
    .filter((block) => block?.['type'] === 'tool_use' && typeof block['name'] === 'string')
    .map((block) => {
      const detail = describeToolInput(block['input']);
      return { at, name: block['name'] as string, ...(detail ? { detail } : {}) };
    });
}

/** One line describing what a tool call was aimed at, never its result. */
function describeToolInput(input: unknown): string | undefined {
  if (!input || typeof input !== 'object') return undefined;
  const fields = input as Record<string, unknown>;
  for (const key of ['command', 'file_path', 'path', 'pattern', 'url', 'description']) {
    const value = fields[key];
    if (typeof value === 'string' && value.trim()) {
      const oneLine = value.replace(/\s+/g, ' ').trim();
      return oneLine.length > 200 ? `${oneLine.slice(0, 200)}…` : oneLine;
    }
  }
  return undefined;
}

/**
 * The result object out of a stream-json transcript.
 *
 * The last `type: "result"` line is the same object the non-streaming format
 * returns whole, so the existing parser applies unchanged. When there is no
 * such line — an older CLI, a crash mid-stream — the raw output is parsed as
 * before rather than losing the run entirely.
 */
export function parseClaudeStream(stdout: string): ClaudeResult {
  const lines = stdout.split('\n');
  for (let i = lines.length - 1; i >= 0; i -= 1) {
    const line = lines[i]?.trim();
    if (!line?.startsWith('{')) continue;
    try {
      if ((JSON.parse(line) as { type?: string }).type === 'result') return parseClaudeResult(line);
    } catch {
      // Not the result line; keep walking backwards.
    }
  }
  return parseClaudeResult(stdout);
}

/** Turn an abort subtype into something the retry prompt can act on. */
export function describeAbort(subtype: string): string {
  switch (subtype) {
    case 'unparseable':
      return (
        'the claude CLI ended without a result object, so the work cannot be taken as complete. ' +
        'Its cost is unknown.'
      );
    case 'error_max_turns':
      return (
        'the worker ran out of turns before finishing — its work is incomplete. ' +
        'Either the task is too large for one task, or max_turns is too low.'
      );
    case 'error_during_execution':
      return 'the worker hit an error partway through — its work is incomplete.';
    case 'error_max_budget_usd':
      return (
        'the agent reached the cost budget it was given (--max-budget-usd) and was stopped — ' +
        'its work is incomplete. The run or task cost ceiling is what set that budget.'
      );
    case 'error_max_structured_output_retries':
      return (
        'the agent could not produce output matching the required JSON schema, ' +
        'and gave up after retrying.'
      );
    default:
      return `the worker ended with subtype "${subtype}" rather than completing.`;
  }
}

export class AgentInvoker {
  /**
   * @param pricing the config's `pricing` table, for providers that report
   *   tokens rather than dollars. Built-in estimates fill whatever it omits.
   */
  constructor(
    private readonly agent: AgentConfig,
    private readonly pricing: Record<string, PriceConfig> = {},
  ) {}

  get provider(): string {
    return this.agent.provider;
  }

  get label(): string {
    return this.agent.model ? `${this.agent.provider}:${this.agent.model}` : this.agent.provider;
  }

  async invoke(prompt: string, opts: InvokeOptions): Promise<AgentRun> {
    const started = Date.now();
    try {
      return await (this.agent.provider === 'claude'
        ? this.invokeClaude(prompt, opts, started)
        : this.invokeCodex(prompt, opts, started));
    } catch (error) {
      const spawnError = error as NodeJS.ErrnoException & { path?: string };
      if (spawnError.code !== 'ENOENT' || spawnError.path !== this.provider || !existsSync(opts.cwd)) throw error;
      const providerFailure = missingProviderCli(spawnError.message);
      if (!providerFailure) throw error;
      return {
        text: '', ok: false, costUsd: 0, costKnown: true, durationMs: Date.now() - started,
        toolEventsSupported: false, error: spawnError.message, providerFailure,
      };
    }
  }

  private async invokeClaude(
    prompt: string,
    opts: InvokeOptions,
    started: number,
  ): Promise<AgentRun> {
    // The system prompt and the deny settings travel as files. Both are
    // content rather than flags, and content does not survive cmd.exe.
    const deny = opts.denyCommands ?? [];
    const needsDir = Boolean(opts.systemPrompt) || deny.length > 0;
    const dir = needsDir ? mkdtempSync(join(tmpdir(), 'kalfa-')) : undefined;

    try {
      const extras: ClaudeArgExtras = {};
      if (dir && opts.systemPrompt) {
        extras.systemPromptFile = join(dir, 'system-prompt.md');
        writeFileSync(extras.systemPromptFile, opts.systemPrompt, 'utf8');
      }
      if (dir && deny.length > 0) {
        extras.settingsFile = join(dir, 'settings.json');
        writeFileSync(extras.settingsFile, JSON.stringify(denySettings(deny), null, 2), 'utf8');
      }
      if (opts.outputSchema !== undefined) extras.jsonSchema = opts.outputSchema;
      if (opts.maxBudgetUsd !== undefined) extras.maxBudgetUsd = opts.maxBudgetUsd;

      const args = claudeArgs(this.agent, extras);
      const res = await runProcess('claude', args, prompt, {
        cwd: opts.cwd,
        timeoutMs: this.agent.timeout_ms,
        ...(opts.signal ? { signal: opts.signal } : {}),
        ...(opts.onSpawn ? { onSpawn: opts.onSpawn } : {}),
        ...(opts.onOutput ? { onOutput: opts.onOutput } : {}),
        ...(opts.onToolEvent
          ? {
              onLine: (line: string): void => {
                for (const event of toolEventsFromLine(line)) opts.onToolEvent?.(event);
              },
            }
          : {}),
      });

      const parsed = parseClaudeStream(res.stdout);
      const durationMs = Date.now() - started;
      const ok = res.code === 0 && !res.timedOut && !parsed.aborted;
      // No result object: the CLI never reported a cost, so 0 is not a cost.
      const costKnown = parsed.subtype !== 'unparseable';
      // On Windows a missing executable is reported by cmd.exe on stderr.
      const shellFailure = !costKnown && res.code !== 0 ? missingProviderCli(res.stderr) : undefined;
      const providerFailure = opts.signal?.aborted || parsed.budgetExceeded
        ? undefined : parsed.providerFailure ?? shellFailure;

      const error = res.timedOut
        ? `timed out after ${this.agent.timeout_ms}ms`
        : parsed.aborted && (costKnown || res.code === 0)
          ? describeAbort(parsed.subtype)
          : `claude exited ${res.code}: ${res.stderr.trim().slice(-2000)}`;

      return {
        text: parsed.text,
        ok,
        ...(providerFailure ? { providerFailure } : {}),
        costUsd: parsed.costUsd,
        costQuality: costKnown ? 'reported' : 'unknown',
        costKnown,
        durationMs,
        toolEventsSupported: true,
        commandLine: res.commandLine,
        ...(parsed.budgetExceeded ? { budgetExceeded: true } : {}),
        ...(res.pid !== undefined ? { pid: res.pid } : {}),
        ...(res.lastOutputAt ? { lastOutputAt: res.lastOutputAt } : {}),
        ...(parsed.sessionId ? { sessionId: parsed.sessionId } : {}),
        ...(ok ? {} : { error: providerFailure?.message ?? error }),
      };
    } finally {
      if (dir) removeScratch(dir);
    }
  }

  private async invokeCodex(
    prompt: string,
    opts: InvokeOptions,
    started: number,
  ): Promise<AgentRun> {
    // --output-schema and --output-last-message both want real files.
    const dir = mkdtempSync(join(tmpdir(), 'kalfa-'));
    const lastMessagePath = join(dir, 'last-message.txt');
    let schemaPath: string | undefined;
    if (opts.outputSchema) {
      schemaPath = join(dir, 'schema.json');
      writeFileSync(schemaPath, JSON.stringify(opts.outputSchema, null, 2), 'utf8');
    }

    try {
      const args = codexArgs(this.agent, schemaPath);
      args.push('--output-last-message', lastMessagePath);
      // Codex has no --append-system-prompt; the contract rides in the prompt.
      const fullPrompt = opts.systemPrompt ? `${opts.systemPrompt}\n\n---\n\n${prompt}` : prompt;

      // Codex reports tokens, not dollars. The running estimate is what lets
      // a ceiling apply to it at all — but usage arrives when a turn
      // completes, not as it accrues, so killing on it is a backstop for a
      // long multi-turn run rather than a meter. The ceiling checks Kalfa
      // makes before every invocation are the main defence.
      const usage = new CodexUsage();
      const price = priceFor(this.agent, this.pricing);
      const estimate = (): number | undefined =>
        usage.seen && price ? estimateCostUsd(usage.total(), price) : undefined;
      const killer = new AbortController();
      const forwardAbort = (): void => killer.abort();
      opts.signal?.addEventListener('abort', forwardAbort, { once: true });
      let budgetKill: { estimateUsd: number; budgetUsd: number } | undefined;

      let res: SpawnResult;
      try {
        res = await runProcess('codex', args, fullPrompt, {
          cwd: opts.cwd,
          timeoutMs: this.agent.timeout_ms,
          signal: killer.signal,
          ...(opts.onSpawn ? { onSpawn: opts.onSpawn } : {}),
          ...(opts.onOutput ? { onOutput: opts.onOutput } : {}),
          onLine: (line) => {
            usage.add(line);
            const spent = estimate();
            if (
              budgetKill === undefined &&
              opts.maxBudgetUsd !== undefined &&
              spent !== undefined &&
              spent > opts.maxBudgetUsd
            ) {
              budgetKill = { estimateUsd: spent, budgetUsd: opts.maxBudgetUsd };
              killer.abort();
            }
          },
        });
      } finally {
        opts.signal?.removeEventListener('abort', forwardAbort);
      }

      let answerFile: string | undefined;
      try {
        answerFile = readFileSync(lastMessagePath, 'utf8');
      } catch {
        // No file at all: the outcome falls back to stdout, which carries no
        // evidence of having finished.
      }

      const outcome = codexOutcome({
        answerFile,
        // stdout is a JSONL event log under --json; the fallback answer is
        // the last agent message in it, not the log itself.
        stdout: codexMessageFromJsonl(res.stdout) ?? res.stdout,
        code: res.code,
        timedOut: res.timedOut,
        timeoutMs: this.agent.timeout_ms,
        stderr: res.stderr,
        budgetKill,
      });
      const { text, ok, lingered } = outcome;
      const providerFailure = opts.signal?.aborted || outcome.budgetExceeded
        ? undefined : codexProviderFailure(res.stdout, res.stderr);
      const estimated = estimate();
      const costQuality: CostQuality = estimated !== undefined ? 'estimated' : 'unknown';
      return {
        text,
        ok: ok && !providerFailure,
        ...(providerFailure ? { providerFailure } : {}),
        // An estimate from token counts and a price table, labelled as such
        // everywhere it is shown. With no usage reported, or no price for the
        // model, it is 0 and unknown — a floor, never a guess.
        costUsd: estimated ?? 0,
        costQuality,
        costKnown: costQuality !== 'unknown',
        ...(outcome.budgetExceeded ? { budgetExceeded: true } : {}),
        durationMs: Date.now() - started,
        // `codex exec` reports no per-turn tool activity on stdout. Said
        // plainly rather than left as silence: an operator watching a reviewer
        // print nothing for four minutes should know that is the CLI, not a
        // hang, and the stdout artifact plus the pid are what they get instead.
        toolEventsSupported: false,
        commandLine: res.commandLine,
        ...(res.pid !== undefined ? { pid: res.pid } : {}),
        ...(res.lastOutputAt ? { lastOutputAt: res.lastOutputAt } : {}),
        // Salvaged, never silently. The work stands, but a CLI that has to be
        // killed every time is costing the whole timeout on every task, and
        // that is a thing to go and fix rather than to absorb quietly.
        ...(outcome.note ? { note: outcome.note } : {}),
        ...(providerFailure ? { error: providerFailure.message } : outcome.error ? { error: outcome.error } : {}),
      };
    } finally {
      removeScratch(dir);
    }
  }
}

/**
 * Remove a call's scratch directory. On Windows a file the agent just wrote can
 * still be held open for a moment (the agent's process tree, an indexer, an
 * antivirus scan), and rmSync then fails with EPERM or EBUSY. A leftover temp
 * directory must never end the run, so retry briefly and then leave it.
 */
export function removeScratch(dir: string, rm: typeof rmSync = rmSync): void {
  try {
    rm(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  } catch {
    // Left in the OS temp directory; harmless.
  }
}
