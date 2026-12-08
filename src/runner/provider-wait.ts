import { setTimeout as sleep } from 'node:timers/promises';
import {
  firstLine,
  type ProviderFailure,
  PROVIDER_UNAVAILABLE_PREFIX,
  providerResetAt,
} from '../agents/provider-failure.js';
import type { AgentInvoker, InvokeOptions } from '../agents/provider.js';
import type { Redactor } from '../state/redact.js';
import type { AgentRun } from '../types.js';

const MINUTE = 60_000;
const BACKOFF_MINUTES = [1, 2, 5, 10, 15];

export interface ProviderClock {
  now: () => number;
  sleep: (ms: number, signal: AbortSignal) => Promise<void>;
}

const realClock: ProviderClock = {
  now: Date.now,
  sleep: (ms, signal) => sleep(ms, undefined, { signal }),
};

export type ProviderEvent =
  | { type: 'provider_wait'; provider: string; taskId: string; message: string; waitMs: number; retryAt?: string }
  | { type: 'provider_unavailable'; provider: string; taskId: string; reason: string };

export class ProviderPaused extends Error {
  /**
   * Set only on the error thrown by the call whose provider gave up: which
   * provider, and its failure with the message redacted to its first line.
   * A caller that names its own role in the report (the replan planner,
   * ADR 0151) reads it; the stop reason stays `provider unavailable: ...`.
   */
  constructor(
    message: string,
    readonly failure?: { provider: string; failure: ProviderFailure },
  ) {
    super(message);
  }
}

export class ProviderWait {
  private readonly shutdown = new AbortController();
  private waiting = 0;
  private stopped?: ProviderPaused;

  constructor(
    private readonly minutes: number,
    private readonly report: (event: ProviderEvent) => void,
    private readonly redactor: Redactor,
    private readonly clock: ProviderClock = realClock,
    private readonly signal?: AbortSignal,
  ) {}

  get isWaiting(): boolean {
    return this.waiting > 0;
  }

  get reason(): string | undefined {
    return this.stopped?.message;
  }

  check(): void {
    if (this.stopped) throw this.stopped;
  }

  wrap(agent: AgentInvoker, taskId: string, charge: (run: AgentRun) => void) {
    return {
      label: agent.label,
      provider: agent.provider,
      invoke: (prompt: string, opts: InvokeOptions) => this.invoke(agent, taskId, prompt, opts, charge),
    };
  }

  private async invoke(
    agent: AgentInvoker,
    taskId: string,
    prompt: string,
    opts: InvokeOptions,
    charge: (run: AgentRun) => void,
  ): Promise<AgentRun> {
    let deadline: number | undefined;
    let budget = opts.maxBudgetUsd;
    const onUserAbort = (): void => this.shutdown.abort();

    for (let retry = 0;; retry += 1) {
      this.check();
      const run = await agent.invoke(prompt, budget === undefined ? opts : { ...opts, maxBudgetUsd: budget });
      const failure = run.providerFailure;
      if (!failure) return run;
      charge(run);
      this.check();
      if (this.signal?.aborted) throw new ProviderPaused('aborted by user');
      if (budget !== undefined) budget -= run.costUsd;

      const now = this.clock.now();
      deadline ??= now + this.minutes * MINUTE;
      const remaining = deadline - now;
      const message = firstLine(this.redactor.redact(failure.message).text);
      if (failure.kind === 'transient' && remaining > 0 && (budget === undefined || budget > 0)) {
        const resetAt = providerResetAt(failure.message, now);
        const backoff = BACKOFF_MINUTES[Math.min(retry, BACKOFF_MINUTES.length - 1)]! * MINUTE;
        const delay = resetAt !== undefined && resetAt > now ? resetAt - now : backoff;
        const waitMs = Math.min(delay, remaining);
        const canRetry = delay <= remaining;
        this.waiting += 1;
        this.signal?.addEventListener('abort', onUserAbort, { once: true });
        try {
          this.report({
            type: 'provider_wait', provider: agent.provider, taskId, message, waitMs,
            ...(canRetry ? { retryAt: new Date(now + waitMs).toISOString() } : {}),
          });
          await this.clock.sleep(waitMs, this.shutdown.signal);
        } catch (error) {
          if (!this.shutdown.signal.aborted) throw error;
        } finally {
          this.signal?.removeEventListener('abort', onUserAbort);
          this.waiting -= 1;
        }
        this.check();
        if (this.signal?.aborted) throw new ProviderPaused('aborted by user');
        if (canRetry && this.clock.now() <= deadline) continue;
      }

      const reason = `${PROVIDER_UNAVAILABLE_PREFIX}${agent.provider}: ${message}`;
      this.stopped = new ProviderPaused(reason);
      this.report({ type: 'provider_unavailable', provider: agent.provider, taskId, reason });
      this.shutdown.abort();
      throw new ProviderPaused(reason, { provider: agent.provider, failure: { ...failure, message } });
    }
  }
}
