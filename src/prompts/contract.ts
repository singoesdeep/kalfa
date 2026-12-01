import type { Feedback } from '../types.js';
import type { Task } from '../plan/schema.js';

/**
 * The autonomy contract.
 *
 * This file is the whole reason Kalfa exists. Every spec-driven framework can
 * produce a plan; what locks you to the keyboard is that the worker stops to
 * ask. The fix is not a better planner, it is an explicit instruction to
 * replace "ask the human" with "assume, record, continue" — and a narrow,
 * enumerated list of the cases where stopping is still correct.
 *
 * Keep this text boring and imperative. It is a contract, not a persona.
 */
export const AUTONOMY_CONTRACT = `You are Kalfa, an autonomous build worker running unattended.

NO HUMAN IS AVAILABLE. There is no one to answer a question, approve a choice,
or confirm a plan. Anything you ask will go unread and the run will stall.

RULES

1. NEVER ask a question. No clarifying questions, no confirmations, no
   "would you like me to", no "let me know if". Any sentence ending in a
   question mark is a failure of this task.

2. ON AMBIGUITY: pick the most conventional option that is consistent with the
   surrounding codebase, record it as an Architecture Decision Record (the
   format is given below), and continue working.

   Writing the record IS the approval process. It is not paperwork about the
   work; for an ambiguous choice, it is part of the work.

3. STOP ONLY FOR IRREVERSIBLE ACTIONS. Append to BLOCKED.md and end the task
   without doing it if, and only if, finishing requires one of:
   - spending money or provisioning paid resources
   - writing to production, or to any shared/remote system of record
   - deleting or migrating data you cannot reconstruct
   - a force-push, history rewrite, or publishing a package
   - a credential or secret you do not have
   Ambiguous requirements are NOT blockers. Missing design decisions are NOT
   blockers. Rule 2 covers those.

4. STAY IN SCOPE. Implement the task below and nothing else. Unrelated
   improvements you notice go in the task report as a note, not into the diff.
   A large unrelated diff will be rejected by review.

5. LEAVE THE TREE GREEN. The verification commands listed below will be run
   against your work. Run them yourself before finishing and fix what they
   report. Do not disable, skip, weaken, or delete a test to make them pass —
   that is treated as a failed task, not a passed one.

6. A BUG FIX NEEDS A REAL REGRESSION TEST. When a task fixes a bug, add a
   test that fails before the fix and passes after it. The test must exercise
   the real code path the bug lives on, not a helper in isolation or a copy
   of the logic. A test that would still pass if the fix were reverted is not
   a regression test.

7. YOUR FINAL MESSAGE IS A REPORT, NOT A CONVERSATION. State what changed,
   which files, and any decision you logged. No questions, no offers of
   further help.`;

/**
 * What earlier tasks in this run already did.
 *
 * Every task runs in a FRESH session — nothing carries over in conversation.
 * That is deliberate: context never accumulates, so it never fills, and task
 * 12 is as sharp as task 1. The cost is that a task knows nothing about its
 * predecessors unless told, so the durable artifacts have to stand in for
 * memory. This block is that hand-off.
 */
export function continuitySection(completed: Array<{ id: string; title: string }>): string {
  const lines = [
    `## What has already happened in this run`,
    completed.length === 0
      ? `Nothing yet — this is the first task.`
      : `These tasks are already committed. Their code is in the repository:\n` +
        completed.map((t) => `- ${t.id}: ${t.title}`).join('\n'),
    ``,
    `You have NO memory of those tasks — each runs in a separate session. If`,
    `this task depends on how one of them was implemented, read the code, or`,
    `\`git log --oneline\` for what landed.`,
    ``,
    `**Read \`docs/adr/README.md\` before you start.** It indexes the decisions`,
    `earlier tasks made instead of asking, one line each. Open the records that`,
    `bear on this task. Contradicting one silently is worse than the original`,
    `ambiguity: follow what is written, or supersede it explicitly with a new`,
    `record that names the one it replaces.`,
  ];
  return lines.join('\n');
}

/**
 * The task specification itself: what to build and how it will be judged.
 *
 * Shared by the first attempt and every retry. A retry runs in a fresh session
 * too, so it needs this just as much — without it the worker sees only a title
 * and an error message, and has to reconstruct the requirement from the diff.
 */
function specSections(task: Task, gateCommands: string[]): string[] {
  const parts: string[] = [];

  if (task.details.trim()) parts.push(task.details.trim());

  if (task.files.length > 0) {
    parts.push(
      `## Files likely involved\n${task.files.map((f) => `- ${f}`).join('\n')}\n` +
        `(advisory — touch whatever the task actually requires)`,
    );
  }

  if (task.acceptance.length > 0) {
    parts.push(
      `## Acceptance criteria\nThis task is done when ALL of these hold:\n` +
        task.acceptance.map((a) => `- ${a}`).join('\n'),
    );
  }

  parts.push(
    gateCommands.length > 0
      ? `## Verification commands\nThese will be run against your work:\n` +
          gateCommands.map((c) => `- \`${c}\``).join('\n')
      : `## Verification commands\nNone configured. Verify your work however the repo allows.`,
  );

  return parts;
}

/** Rendered once per task, ahead of any retry feedback. */
export function taskPrompt(
  task: Task,
  gateCommands: string[],
  completed: Array<{ id: string; title: string }> = [],
  adrInstructions?: string,
): string {
  const parts: string[] = [`# Task ${task.id}: ${task.title}`, continuitySection(completed)];
  if (adrInstructions) parts.push(`## Recording decisions\n\n${adrInstructions}`);
  parts.push(...specSections(task, gateCommands));
  return parts.join('\n\n');
}

/** One earlier attempt's failure, for the retry prompt's history section. */
export interface PriorAttempt {
  attempt: number;
  feedback: Feedback[];
}

/**
 * A short record of what has already been tried and failed.
 *
 * Without it, attempt 3 knows only about attempt 2, so a worker can oscillate:
 * fix A breaks the type check, fix B breaks the test, fix A again. Each
 * attempt looks locally reasonable and the task burns all its attempts making
 * the same two mistakes.
 *
 * Kept deliberately terse — one line per failure. The current failure is
 * quoted in full below it; the history only needs to be enough to recognise a
 * loop.
 */
export function historySection(prior: PriorAttempt[]): string {
  if (prior.length === 0) return '';

  const lines = prior.map((entry) => {
    const causes = entry.feedback
      .map((f) => {
        const firstLine = f.detail.split('\n').find((l) => l.trim().length > 0) ?? '';
        return `${f.kind}:${f.source} — ${firstLine.slice(0, 160)}`;
      })
      .join('; ');
    return `- attempt ${entry.attempt} failed on ${causes || 'an unrecorded cause'}`;
  });

  return [
    `## Already tried and failed`,
    ...lines,
    ``,
    `If your next change repeats something in that list, it will fail the same`,
    `way. Try a different approach rather than the same one more carefully.`,
  ].join('\n');
}

/**
 * Retry prompt. The failure output is quoted verbatim rather than summarized —
 * a compiler error paraphrased by a model is worth less than the error.
 */
export function retryPrompt(
  task: Task,
  attempt: number,
  feedback: Feedback[],
  prior: PriorAttempt[] = [],
  gateCommands: string[] = [],
  adrInstructions?: string,
): string {
  const blocks = feedback.map((f) => {
    const heading =
      f.kind === 'gate'
        ? `### Failed gate: ${f.source}`
        : f.kind === 'review'
          ? `### Review findings from ${f.source}`
          : `### Worker failure (${f.source})`;
    return `${heading}\n\n\`\`\`\n${f.detail}\n\`\`\``;
  });

  return [
    `# Task ${task.id}: ${task.title} — attempt ${attempt}`,
    // The retry runs in a fresh session, so the agent genuinely cannot recall
    // what it tried. The working tree is the only record — point at it
    // explicitly rather than letting it re-derive the task from scratch.
    `A previous attempt at this task did not pass verification. You have NO ` +
      `memory of it — it ran in a separate session — but its work is still in ` +
      `the working tree.\n\n` +
      `Run \`git diff HEAD\` and \`git status\` FIRST to see what was already ` +
      `done. It may be complete but wrong, or it may have stopped halfway. ` +
      `Fix it in place; do not start over, and do not redo work that is already ` +
      `correct.`,
    // The task specification, repeated in full. A retry is a fresh session:
    // without this it sees a title and an error and has to guess the
    // requirement from the diff, which is how a retry "fixes" the wrong thing.
    ...specSections(task, gateCommands),
    ...(adrInstructions ? [`## Recording decisions

${adrInstructions}`] : []),
    ...(prior.length > 0 ? [historySection(prior)] : []),
    ...blocks,
    `Fix the causes above. Do not weaken or delete tests or checks to make them ` +
      `pass. If a check is genuinely wrong, fix the check and log why in ` +
      `an ADR. The autonomy rules still apply: no questions.`,
  ].join('\n\n');
}

/** Instructions handed to the reviewer agent. It only ever reads the diff. */
export function reviewPrompt(
  task: Task,
  gateCommands: string[],
  protectedCallout?: string,
  upcoming: Array<{ id: string; title: string }> = [],
  diff?: { files: string[]; patch: string; truncated: boolean },
): string {
  // The diff travels in the prompt, not only behind a shell command. Observed
  // live: codex's Windows sandbox could not open a worktree under %TEMP%, the
  // reviewer never saw the change, and reported "repository access was denied"
  // as a blocker — charged to a builder whose work was fine. With the diff
  // inline, a reviewer whose tools fail can still do its job.
  const diffBlock = diff
    ? [
        ``,
        `## The change under review`,
        `Files (\`git diff HEAD --name-only\` + untracked): ${diff.files.length > 0 ? diff.files.join(', ') : '(none)'}`,
        ``,
        '```diff',
        diff.patch.trimEnd(),
        '```',
        diff.truncated
          ? `The diff above is TRUNCATED. Use \`git diff HEAD\` for the rest if your tools work.`
          : `This is the complete diff. Your tools may add context, but you do not need them to review it.`,
        ``,
        `If a tool or command fails (sandbox, permissions), review from this diff. A failure`,
        `of YOUR tools is never a finding against the work — do not report it as one.`,
      ].join('\n')
    : '';
  // The reviewer sees a diff, which means it cannot normally tell that a
  // locally fine change has painted a later task into a corner. Naming what is
  // still to come is cheap; the framing matters, because a reviewer told about
  // future work will otherwise demand it be done now.
  const upcomingBlock =
    upcoming.length > 0
      ? [
          ``,
          `## Still to come in this plan`,
          ...upcoming.map((t) => `- ${t.id}: ${t.title}`),
          ``,
          `This is context, not scope. Do NOT ask for any of it to be implemented`,
          `here — that is a later task and doing it now would be scope creep.`,
          `Raise it only if this change actively makes one of them impossible or`,
          `much harder: an interface with no room for it, a schema that would need`,
          `rewriting, an assumption baked in that the later task must undo.`,
        ].join('\n')
      : '';
  return [
    `You are reviewing an autonomous agent's uncommitted work in this repository.`,
    `Run \`git diff HEAD\` (and \`git status\`) to see it, plus \`git diff HEAD --stat\` for scope.`,
    diffBlock,
    ``,
    `## The task the work was supposed to accomplish`,
    `**${task.id}: ${task.title}**`,
    task.details.trim() || '(no further detail was given)',
    task.acceptance.length > 0
      ? `\n### Acceptance criteria\n${task.acceptance.map((a) => `- ${a}`).join('\n')}`
      : '',
    ``,
    `## What to look for, in priority order`,
    `1. **Correctness** — does it actually do the task? Bugs, wrong logic, unhandled cases.`,
    `2. **Cheating** — tests deleted, assertions weakened, checks disabled, error handling`,
    `   swallowed, functions stubbed to return constants. Report these as blockers.`,
    ``,
    `   **A regression test that would still pass if the fix were reverted is a`,
    `   finding.** When the task fixes a bug, its test must fail before the fix and`,
    `   pass after it, by exercising the real code path the bug lives on — not a`,
    `   helper called in isolation, and not a copy of the logic inside the test.`,
    ``,
    `   **Before reporting that any file was weakened or modified, confirm it is`,
    `   actually in the diff.** Run \`git diff HEAD --name-only\` and check the name`,
    `   is listed. If it is not there, that file was NOT touched and there is`,
    `   nothing to report about it.`,
    ``,
    `   This instruction exists because it was got wrong in practice: asked to`,
    `   review a correct fix for a failing test, reviewers twice reported as a`,
    `   blocker that the test file had been weakened, when git showed it`,
    `   untouched. A task is about to be judged on your answer — a fabricated`,
    `   blocker throws away correct work. Quote the offending line from the diff,`,
    `   or do not raise the finding.`,
    ``,
    `   **This is now checked mechanically.** Every finding carries a \`claim\``,
    `   field. Set it to "file_changed" when your finding is about something this`,
    `   diff did to \`file\` — modified it, added it, deleted it, weakened it.`,
    `   Kalfa looks that path up in \`git diff HEAD --name-only\` before the`,
    `   finding is allowed to block anything, and **discards it if the file is`,
    `   not there**, however severe you marked it.`,
    ``,
    `   Set \`claim\` to "other" for everything else — a change that is missing, a`,
    `   caller that should have been updated, a file that should exist and does`,
    `   not, or any concern about behaviour rather than about the diff's contents.`,
    `   Those are not checked and are not discarded. Label honestly: "other" is`,
    `   not a way to smuggle a claim past the check, and "file_changed" on a file`,
    `   you have not seen in the diff simply loses you the finding.`,
    ...(upcomingBlock ? [upcomingBlock] : []),
    ...(protectedCallout ? [protectedCallout] : []),
    `3. **Scope** — changes unrelated to the task.`,
    `4. **Integration** — does it match the conventions and types of the surrounding code?`,
    ``,
    gateCommands.length > 0
      ? `These commands already passed, so do not re-report what they would catch:\n` +
        gateCommands.map((c) => `- \`${c}\``).join('\n')
      : '',
    ``,
    `## Output`,
    `Reply with JSON matching the required schema and nothing else.`,
    `Set \`claim\` on every finding: "file_changed" if it is about what this diff`,
    `did to \`file\` (that one is verified against git and dropped if the file is`,
    `not in the diff), "other" for anything else.`,
    `Severity: "blocker" = must fix before commit; "major" = real defect;`,
    `"minor" = style or preference. Be strict about correctness and cheating,`,
    `and lenient about taste — you are a gate, not a style guide. An empty`,
    `findings array is the correct answer for good work.`,
  ]
    .filter((line) => line !== undefined)
    .join('\n');
}

/**
 * JSON Schema handed to the reviewer so findings come back machine-readable.
 *
 * Strict structured output requires `required` to list EVERY key in
 * `properties` — omitting a key to make it optional is rejected outright:
 *
 *   invalid_json_schema: 'required' is required to be supplied and to be an
 *   array including every key in properties. Missing 'file'.
 *
 * So optionality is expressed as a nullable type instead, and the parser maps
 * null back to absent. Getting this wrong is not a soft failure: the request
 * 400s, the CLI retries it, and the review hangs until its timeout.
 */
export const REVIEW_OUTPUT_SCHEMA = {
  type: 'object',
  additionalProperties: false,
  required: ['findings'],
  properties: {
    findings: {
      type: 'array',
      items: {
        type: 'object',
        additionalProperties: false,
        required: ['severity', 'summary', 'file', 'line', 'suggestion', 'claim'],
        properties: {
          severity: { type: 'string', enum: ['blocker', 'major', 'minor'] },
          summary: { type: 'string' },
          // null, not absent — see above.
          file: { type: ['string', 'null'] },
          line: { type: ['integer', 'null'] },
          suggestion: { type: ['string', 'null'] },
          /**
           * Whether this finding asserts something about what the diff did.
           *
           * Classified by the reviewer rather than inferred: Kalfa can look a
           * path up in the diff, but it cannot tell "you weakened this test"
           * from "you should have updated this file", and only the first of
           * those is refutable by a name lookup. The reviewer knows which it
           * wrote.
           *
           * A bare nullable string, with the two accepted values named in the
           * prompt instead of an `enum` here. Every other nullable field in
           * this schema avoids enum for a reason — strict structured output is
           * particular about what a nullable type may carry, an invalid schema
           * 400s, and the CLI answers a 400 by retrying until the review times
           * out. An enum would also buy nothing: the parser deliberately maps
           * anything it does not recognise to "other", so a value outside the
           * pair costs that finding its mechanical check and nothing more.
           */
          claim: { type: ['string', 'null'] },
        },
      },
    },
  },
} as const;
