import { z } from 'zod';
import { DEFAULT_PROTECTED_PATHS } from '../gates/protected.js';

/**
 * Commands a builder must not run, whatever its permission mode.
 *
 * Each is something git cannot undo for you, or something that leaves the
 * machine: the contract already says to stop before these, and this makes the
 * stop mechanical. Claude Code permission-rule syntax; `:*` is a prefix match.
 *
 * Every git and publish rule is stated twice, for Bash and for PowerShell. On
 * Windows `claude -p` offers the builder a PowerShell tool beside Bash (seen
 * in the 2.1.x session tool list), and a Bash-only deny list would leave
 * `git push` one tool away. A PowerShell rule on a machine without that tool
 * costs a debug-log warning and nothing else.
 */
const IRREVERSIBLE = [
  'git push',
  'git push:*',
  'git reset --hard:*',
  'git clean:*',
  'git rebase:*',
  'git filter-branch:*',
  'git stash drop:*',
  'git stash clear:*',
  'npm publish:*',
  'pnpm publish:*',
  'yarn publish:*',
];
export const DEFAULT_DENY_COMMANDS = [
  ...IRREVERSIBLE.map((command) => `Bash(${command})`),
  'Bash(rm -rf:*)',
  ...IRREVERSIBLE.map((command) => `PowerShell(${command})`),
];

/**
 * `kalfa.yaml` — the operating envelope for an unattended run.
 *
 * Every field here exists to answer one question: what is Kalfa allowed to do
 * while nobody is watching, and what must be true before it commits?
 */

export const ProviderSchema = z.enum(['claude', 'codex']);
export type Provider = z.infer<typeof ProviderSchema>;

export const AgentSchema = z
  .object({
    provider: ProviderSchema,
    /** Provider-native model id or alias. Omitted uses the CLI's default. */
    model: z.string().optional(),
    /**
     * claude permission mode.
     *
     * `acceptEdits` is NOT enough for a builder. It auto-approves file edits
     * but not Bash, so an unattended worker that needs to run the test suite
     * stops and reports "I need your approval to run ...". It looks like a
     * successful run — the CLI exits zero and the summary reads like a
     * report — while the work is actually unverified.
     *
     * A builder therefore wants `bypassPermissions`. That is a real grant of
     * power, and the reason it is acceptable here is the surrounding
     * machinery: preflight refuses a dirty tree, work happens on a branch
     * Kalfa cut, every task is its own commit, and nothing ever pushes. Git
     * is the undo button.
     */
    permission_mode: z
      .enum(['acceptEdits', 'bypassPermissions', 'dontAsk', 'auto'])
      .default('bypassPermissions'),
    /** codex sandbox policy. Ignored for the claude provider. */
    sandbox: z.enum(['read-only', 'workspace-write', 'danger-full-access']).default('workspace-write'),
    max_turns: z.number().int().positive().optional(),
    /**
     * Tool restrictions, claude provider only. The reviewer should be denied
     * write tools: a reviewer that can edit is a second builder, and it will
     * "fix" what it finds instead of reporting it.
     */
    allowed_tools: z.array(z.string()).optional(),
    disallowed_tools: z.array(z.string()).optional(),
    /**
     * The built-in tools that exist at all, claude provider only (`--tools`).
     * Narrower than disallowed_tools: a tool not listed here is not offered,
     * including ones added by a newer CLI that no deny list anticipated.
     */
    tools: z.array(z.string().min(1)).min(1).optional(),
    /**
     * Load no MCP servers from the user's or project's configuration, claude
     * provider only (`--strict-mcp-config`). A reviewer should not inherit
     * whatever servers the operator happens to have installed.
     */
    strict_mcp_config: z.boolean().optional(),
    /** Extra directories the agent may write to, beyond the repo root. */
    add_dirs: z.array(z.string()).default([]),
    /** Appended to the provider's system prompt, after Kalfa's own contract. */
    system_prompt_append: z.string().optional(),
    /** Hard wall-clock ceiling for a single invocation. */
    timeout_ms: z.number().int().positive().default(30 * 60 * 1000),
  })
  .strict();

export const GateSchema = z
  .object({
    name: z.string().min(1),
    run: z.string().min(1),
    /**
     * A failing non-required gate is reported and fed back, but does not by
     * itself force a retry. Use for slow or flaky checks.
     */
    required: z.boolean().default(true),
    timeout_ms: z.number().int().positive().default(10 * 60 * 1000),
    /** How much tail output to hand back to the agent on failure. */
    max_output_chars: z.number().int().positive().default(6000),
  })
  .strict();

export const DEFAULT_FOLLOWUP_MAX_FINDINGS_PER_TASK = 6;

export const PolicySchema = z
  .object({
    /** Attempts per task, including the first. */
    max_attempts: z.number().int().min(1).default(3),
    /** Run the reviewer agent after gates pass. */
    review: z.boolean().default(true),
    /** Findings at or above this severity force another attempt. */
    blocking_severity: z.enum(['blocker', 'major', 'minor']).default('major'),
    on_review_churn: z.enum(['block', 'land']).default('block'),
    /**
     * Re-ask the reviewer once before a blocking finding costs the work.
     *
     * On the final attempt a block is not a retry, it is a stash: the work is
     * thrown away. Reviewers are not oracles — one was observed inventing a
     * blocker and withdrawing it when asked again with nothing changed — so a
     * confirming read is cheap insurance at exactly the moment it matters.
     * Only a clean second read overturns the block.
     */
    review_second_opinion: z.boolean().default(true),
    /**
     * Check a finding's claim against the diff before it may block a task.
     *
     * A finding the reviewer labels `file_changed` names a file it says this
     * diff touched. That is looked up in the pending change list, and a finding
     * naming a file git shows untouched is reported and then discarded — it was
     * refuted by the only authority in the room that cannot be talked round.
     * Findings about anything else are untouched by this.
     *
     * Costs nothing and calls no one. Turn it off only if you would rather
     * adjudicate a fabricated blocker yourself in the morning.
     */
    verify_review_claims: z.boolean().default(true),
    /** Commit after each task passes, so a failure never loses earlier work. */
    commit_per_task: z.boolean().default(true),
    /** Branch to create for the run. `{run_id}` is substituted. */
    branch: z.string().default('kalfa/{run_id}'),
    /** Work on the current branch instead of cutting a new one. */
    use_current_branch: z.boolean().default(false),
    /**
     * A task that exhausts its attempts leaves a dirty tree. Stashing keeps
     * the next task honest while preserving the work for you to inspect.
     */
    stash_failed_work: z.boolean().default(true),
    /** Stop the whole run after this many consecutive blocked tasks. */
    abort_after_consecutive_blocks: z.number().int().min(1).default(3),
    provider_wait_minutes: z.number().finite().min(0).default(180),
    /**
     * Ceiling for the entire run.
     *
     * Checked before every attempt and every review, and handed to each claude
     * invocation as `--max-budget-usd <what is left>` so a single runaway call
     * stops itself. A codex invocation is killed once its *estimated* cost
     * passes what is left — see `pricing`.
     */
    max_run_cost_usd: z.number().positive().optional(),
    /**
     * Ceiling for a chain of follow-up runs: this run plus every ancestor
     * reached through `parentRunId`. Checked where max_run_cost_usd is, and
     * hitting it stops the run the same way (SPEC W6). An ancestor whose
     * state cannot be read counts as $0, with one warning.
     */
    max_chain_cost_usd: z.number().positive().optional(),
    /**
     * Globs for files a task should not normally be rewriting — tests and
     * checks. Touching one is not forbidden, it is *reported*: the reviewer is
     * told to verify rather than accept the justification, and the change is
     * surfaced on the board so you see it in the morning.
     *
     * Set to [] to disable. See src/gates/protected.ts for why this is a
     * mechanical check rather than a judgement left to the reviewer.
     */
    protected_paths: z.array(z.string()).default(DEFAULT_PROTECTED_PATHS),
    /**
     * When a task blocks, consult a read-only planner once to revise the part
     * of the plan that has not run yet, instead of skipping everything that
     * declared a dependency on it. See src/plan/replan.ts.
     *
     * The planner may rewrite or drop the blocked task, edit what is still to
     * come and remove dependency edges that were never real. It may not touch
     * a task that is done. Every change it makes is committed, journalled and
     * listed on the board with its reason.
     */
    replan: z.boolean().default(true),
    /** Planner consultations per run, failed ones included. Each one costs money. */
    max_replans: z.number().int().min(0).default(2),
    /**
     * Follow-up rounds `kalfa followup` will plan. A run's round is its
     * parent's plus 1, from the findings ledger; past this, followup refuses
     * and prints the open findings as residual risk (SPEC W5).
     */
    max_followup_rounds: z.number().int().min(1).default(3),
    /** Findings per follow-up task, except when one file alone exceeds this limit. */
    followup_max_findings_per_task: z.number().int().min(1).default(DEFAULT_FOLLOWUP_MAX_FINDINGS_PER_TASK),
    /**
     * Ceiling for one task, across all its attempts and reviews. A task that
     * reaches it is blocked and stashed; the run carries on with the next one.
     * Combined with max_run_cost_usd: each invocation gets the smaller of the
     * two remainders.
     */
    max_task_cost_usd: z.number().positive().optional(),
    /**
     * Shell commands a claude builder is mechanically denied, as Claude Code
     * permission rules. Passed in a `--settings` file as `permissions.deny`,
     * which holds even under bypassPermissions — the contract's "stop for
     * irreversible actions" stops being only a request. Set [] to disable.
     */
    deny_commands: z.array(z.string()).default(DEFAULT_DENY_COMMANDS),
    /**
     * How many independent tasks may run at once. 1 — the default — runs the
     * plan one task at a time, exactly as before.
     *
     * Above 1, every running task gets its own git worktree, cut from the run
     * branch when it starts, with `isolation.setup` run in it; a passed task is
     * rebased onto the run branch and lands as one commit, one landing at a
     * time. Needs `isolation.mode: worktree` and `commit_per_task: true`. See
     * "Running tasks in parallel" in the README for conflicts, reverts and cost.
     */
    parallel: z.number().int().min(1).default(1),
  })
  .strict();

/**
 * What a run writes down about itself.
 *
 * Kalfa's bargain is asynchronous review, and that only holds if a finished
 * run — or a live one — can be interrogated. The defaults keep every piece of
 * evidence a failure needs, and stop short of the one thing that is genuinely
 * sensitive: the prompts, which embed task details and repository content.
 */
export const ObservabilitySchema = z
  .object({
    /** Persist per-attempt stdout/stderr, gate output and reviewer payloads. */
    artifacts: z.boolean().default(true),
    /**
     * Also write each attempt's prompt to its artifact directory.
     *
     * Off by default. A prompt carries the task's details and whatever the
     * planner learned about the repository, and artifacts are made to be
     * pasted into issues.
     */
    capture_prompts: z.boolean().default(false),
    /** Extra regular expressions masked out of everything Kalfa writes. */
    redact_patterns: z.array(z.string()).default([]),
  })
  .strict();

/**
 * How the operator finds out the run needs them.
 *
 * Kalfa owns no integrations — no Slack, no email, no desktop toast. It runs
 * one command and hands it a JSON payload on stdin, which is enough to build
 * any of those in three lines and commits Kalfa to maintaining none of them.
 */
export const NotifySchema = z
  .object({
    /** Shell command receiving the payload on stdin. Nothing fires without it. */
    command: z.string().min(1).optional(),
    /** Which terminal states are worth a notification. */
    on: z
      .array(z.enum(['completed', 'blocked', 'failed']))
      .default(['completed', 'blocked', 'failed']),
    /** A hook that hangs must not hold the run open. */
    timeout_ms: z.number().int().positive().default(30 * 1000),
  })
  .strict();

/**
 * Where the run happens.
 *
 * By default a run never touches your checkout: it gets its own git worktree,
 * on its own branch, outside the repository, and the builder — which runs with
 * bypassPermissions — is pointed at that copy rather than at yours. You can
 * keep working while it runs. `.kalfa/` state stays in your checkout, so
 * `status`, `status --watch` and `doctor` work from where you are.
 *
 * `mode: none` is the old behaviour: the run cuts its branch in your checkout
 * with `git checkout -b`, and refuses to start on a dirty tree.
 */
export const IsolationSchema = z
  .object({
    mode: z.enum(['worktree', 'none']).default('worktree'),
    /**
     * Root directory for run worktrees; each run gets `<dir>/<run-id>`.
     * Default: `<repo-parent>/.kalfa-worktrees/<repo-name>` — outside the
     * repository, so your own test runner and type checker never discover a
     * second copy of the project. Relative paths resolve against the repo.
     */
    dir: z.string().min(1).nullable().default(null),
    /**
     * Commands run once in a fresh worktree before the first task, e.g.
     * `npm ci`. A worktree is a bare checkout: no node_modules, no build
     * output, nothing git ignores. Without this every gate fails for a reason
     * that has nothing to do with the work. A failing command fails the run
     * before any agent is spent.
     */
    setup: z.array(z.string().min(1)).default([]),
    /** Per-command ceiling for `setup`. */
    setup_timeout_ms: z.number().int().positive().default(30 * 60 * 1000),
    /**
     * Keep the worktree after the run. The branch is always kept; with
     * `false` the directory is removed once the run finishes (never when it
     * crashed, so it can still be resumed).
     */
    keep: z.boolean().default(true),
    /**
     * Defaults for `kalfa gc`, whose flags win over them, and, with
     * `auto: true`, a collection with `--yes` semantics when an autopilot
     * chain ends (never when it is interrupted). Absent, nothing changes:
     * `kalfa gc` keeps its built-in defaults and nothing is collected.
     */
    gc: z
      .object({
        /** Keep the newest n finished runs (`--keep`). 0 keeps none beyond those gc always protects. */
        keep: z.number().int().nonnegative().optional(),
        /** Only runs that finished more than this many days ago (`--older-than`). */
        older_than_days: z.number().nonnegative().optional(),
        /** Also remove each run's artifacts directory (`--artifacts`). */
        artifacts: z.boolean().optional(),
        /** Collect at the end of every autopilot chain. */
        auto: z.boolean().default(false),
      })
      .strict()
      .optional(),
  })
  .strict();

/**
 * Per-million-token prices, for providers that report tokens but not dollars.
 *
 * The codex CLI prints token usage and no cost. Multiplying one by a price
 * table gives an ESTIMATE — list prices, no discounts, no plan allowances —
 * and Kalfa labels every figure built from one as such (`~$x`).
 */
export const PriceSchema = z
  .object({
    input_per_mtok: z.number().nonnegative(),
    cached_input_per_mtok: z.number().nonnegative().optional(),
    output_per_mtok: z.number().nonnegative(),
  })
  .strict();

/**
 * Built-in estimates, used when `pricing` names nothing more specific.
 *
 * Keyed by model id, with the provider name as the fallback for "whatever the
 * CLI's default model is". These are list prices as Kalfa last knew them and
 * WILL drift; override them in kalfa.yaml rather than trusting them.
 */
export const DEFAULT_PRICING: Record<string, z.infer<typeof PriceSchema>> = {
  codex: { input_per_mtok: 1.25, cached_input_per_mtok: 0.125, output_per_mtok: 10 },
  'gpt-5': { input_per_mtok: 1.25, cached_input_per_mtok: 0.125, output_per_mtok: 10 },
  'gpt-5-codex': { input_per_mtok: 1.25, cached_input_per_mtok: 0.125, output_per_mtok: 10 },
  'gpt-5-mini': { input_per_mtok: 0.25, cached_input_per_mtok: 0.025, output_per_mtok: 2 },
};

/**
 * The read-only tool set a claude reviewer gets when the config names none.
 *
 * A reviewer that can edit is a second builder: it "fixes" what it should be
 * reporting, and the diff it then approves is partly its own. Denying the
 * write tools removes them from the model entirely; the Bash allowlist lets it
 * read history without being able to change it.
 */
export const CLAUDE_REVIEWER_ALLOWED_TOOLS = [
  'Read',
  'Grep',
  'Glob',
  'Bash(git diff:*)',
  'Bash(git log:*)',
  'Bash(git show:*)',
  'Bash(git status:*)',
];
export const CLAUDE_REVIEWER_DISALLOWED_TOOLS = ['Edit', 'Write', 'MultiEdit', 'NotebookEdit'];
/**
 * The only built-in tools a claude reviewer is offered at all. Without this a
 * `claude -p` session also carries PowerShell, subagents, schedulers and every
 * MCP server the operator has installed; dontAsk denies most of them, but a
 * tool that does not exist cannot be talked into anything. (The CLI adds its
 * StructuredOutput tool on top when --json-schema is given — checked against
 * 2.1.x.)
 */
export const CLAUDE_REVIEWER_TOOLS = ['Read', 'Grep', 'Glob', 'Bash'];

/**
 * Fill in a claude reviewer's read-only defaults, on the raw config.
 *
 * Done before parsing because afterwards a default cannot be told from a
 * choice: permission_mode defaults to bypassPermissions for the builder's
 * sake, and a reviewer that silently inherits it can do anything. Only keys
 * the user left out are filled — an explicit choice always wins.
 */
export function applyReviewerDefaults(raw: unknown): unknown {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return raw;
  const agent = raw as Record<string, unknown>;
  if (agent['provider'] !== 'claude') return raw;
  const toolsGiven =
    agent['allowed_tools'] !== undefined ||
    agent['disallowed_tools'] !== undefined ||
    agent['tools'] !== undefined;
  return {
    ...agent,
    // dontAsk: anything not pre-approved is denied instead of prompted for,
    // which unattended is the only answer there is.
    ...(agent['permission_mode'] === undefined ? { permission_mode: 'dontAsk' } : {}),
    ...(agent['strict_mcp_config'] === undefined ? { strict_mcp_config: true } : {}),
    ...(toolsGiven
      ? {}
      : {
          tools: [...CLAUDE_REVIEWER_TOOLS],
          allowed_tools: [...CLAUDE_REVIEWER_ALLOWED_TOOLS],
          disallowed_tools: [...CLAUDE_REVIEWER_DISALLOWED_TOOLS],
        }),
  };
}

export const AutopilotSchema = z
  .object({
    fix_severity: z.enum(['blocker', 'major', 'minor']).default('major'),
    max_rounds: z.number().int().nonnegative().default(6),
    stall_rounds: z.number().int().positive().default(2),
    max_cost_usd: z.number().finite().nonnegative().nullable().default(null),
  })
  .strict();

export type AutopilotConfig = z.infer<typeof AutopilotSchema>;

export const ConfigSchema = z
  .object({
    agents: z
      .object({
        /** Writes the code. */
        builder: AgentSchema,
        /**
         * Revises the remaining plan when a task blocks (`policy.replan`).
         * Omitted, a read-only claude planner on the builder's model is used.
         * Whatever is configured here, write tools are denied (claude) or the
         * sandbox is forced read-only (codex): a planner that edits code has
         * started the work.
         */
        planner: AgentSchema.optional(),
        /**
         * Reviews the diff. Best from a different vendor than the builder;
         * a claude reviewer is supported and gets read-only defaults.
         */
        reviewer: z.preprocess(applyReviewerDefaults, AgentSchema.optional()),
      })
      .strict(),
    gates: z.array(GateSchema).default([]),
    policy: PolicySchema.default({}),
    autopilot: AutopilotSchema.default({}),
    observability: ObservabilitySchema.default({}),
    notify: NotifySchema.default({}),
    isolation: IsolationSchema.default({}),
    /** Overrides and additions to DEFAULT_PRICING, keyed by model id or provider. */
    pricing: z.record(z.string(), PriceSchema).default({}),
  })
  .strict()
  .superRefine((config, ctx) => {
    const names = new Set<string>();
    for (const gate of config.gates) {
      if (names.has(gate.name)) {
        ctx.addIssue({ code: z.ZodIssueCode.custom, message: `duplicate gate name "${gate.name}"` });
      }
      names.add(gate.name);
    }
    if (config.policy.review && !config.agents.reviewer) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message: 'policy.review is true but agents.reviewer is not configured',
      });
    }
    // A worktree cannot check out the branch your own checkout is on — git
    // refuses — and working on your current branch is exactly what isolation
    // exists to avoid. Said here, where it is free to fix, rather than as a
    // git error at the start of a night.
    if (config.policy.use_current_branch && config.isolation.mode === 'worktree') {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message:
          'policy.use_current_branch needs isolation.mode: none — a worktree runs on its own branch ' +
          'and cannot share the one your checkout is on',
      });
    }
    // Parallel tasks each need a worktree of their own and land as commits.
    // Neither exists in place, and finding that out at task 2 of a night is
    // worse than finding it out here.
    if (config.policy.parallel > 1 && config.isolation.mode !== 'worktree') {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message:
          `policy.parallel: ${config.policy.parallel} needs isolation.mode: worktree — every running task gets ` +
          'a worktree of its own, and in place there is only your checkout. Set parallel: 1 or mode: worktree',
      });
    }
    if (config.policy.parallel > 1 && !config.policy.commit_per_task) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message:
          `policy.parallel: ${config.policy.parallel} needs policy.commit_per_task: true — a parallel task ` +
          'reaches the run branch as its own commit, rebased onto the others',
      });
    }
    // Landing over review means the last attempt is committed on the run
    // branch. Without a commit per task it would be marked done, and its
    // dependents started, on work that exists only in the tree.
    if (config.policy.on_review_churn === 'land' && !config.policy.commit_per_task) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message:
          'policy.on_review_churn: land needs policy.commit_per_task: true — a task landed over review ' +
          'reaches the run branch as its own commit',
      });
    }
    // A redaction pattern that does not compile silently protects nothing, and
    // the artifacts it was meant to scrub are written to disk anyway. Caught
    // here, where a config mistake is free to fix.
    for (const source of config.observability.redact_patterns) {
      try {
        new RegExp(source, 'g');
      } catch (err) {
        ctx.addIssue({
          code: z.ZodIssueCode.custom,
          message: `observability.redact_patterns: "${source}" is not a valid regular expression (${(err as Error).message})`,
        });
      }
    }
  });

export type AgentConfig = z.infer<typeof AgentSchema>;
export type GateConfig = z.infer<typeof GateSchema>;
export type PolicyConfig = z.infer<typeof PolicySchema>;
export type ObservabilityConfig = z.infer<typeof ObservabilitySchema>;
export type NotifyConfig = z.infer<typeof NotifySchema>;
export type IsolationConfig = z.infer<typeof IsolationSchema>;
export type PriceConfig = z.infer<typeof PriceSchema>;
export type KalfaConfig = z.infer<typeof ConfigSchema>;

export const SEVERITY_RANK: Record<'minor' | 'major' | 'blocker', number> = {
  minor: 1,
  major: 2,
  blocker: 3,
};
