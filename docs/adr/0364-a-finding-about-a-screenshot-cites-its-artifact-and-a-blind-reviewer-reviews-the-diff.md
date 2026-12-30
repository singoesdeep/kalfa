# 0364. A finding about a screenshot cites its artifact, and a blind reviewer still reviews the diff

- **Status:** accepted
- **Task:** T2
- **Reversal cost:** moderate

## Context
The reviewer of a build task now gets the images its gates made. They are
artifacts under the user's checkout, outside the worktree and the diff, so the
reviewer names them by absolute paths, or by whatever it shortens them to. The
task fixes that `verify_review_claims` accepts such a finding and that reports
cite the recorded path. It leaves open how sure the match has to be before a
finding's `file` is changed, whose path is checked for existence, and what holds
for a reviewer that cannot see.

## Decision
- `prompts.Screenshot` has a second path, `Artifact`: the value in
  `GateResult.Outputs`. Only the diff review sets it.
- A finding's `file` is replaced by `Artifact` whatever its `claim`, and with
  `verify_review_claims` off too, before anything is captured or checked. It has
  to be the whole path (absolute, recorded, or another spelling that ends in the
  recorded one) or the end of the path of exactly one screenshot. An end that
  also matches a file of the diff is left alone.
- The claim check looks at the diff first and then at the screenshots, with the
  same lenient `PathsMatch`. The closest kind of match decides, so a claim about a
  deleted image is not saved by another one of the same name. What must exist is
  the screenshot's own path, not what the reviewer wrote. A directory names no
  screenshot, because an absolute path has many directories in it.
- A reviewer that cannot see gets a prompt that says so, no paths, and no benefit
  in the claim check: it was given no screenshot. The task goes on, and a note is
  recorded. A reviewer the detection has no entry for counts as unable to see.
- `SameFinding` ignores the attempt number in the path of a gate's output.
  Otherwise the same complaint about a page would count as a new one in every
  attempt, and `on_review_churn: land` could land over it.
- The probe runs just before the review, and only when an image exists.

## Consequences
- Reports and `kalfa followup` cite paths relative to the checkout.
- Work reviewed by a blind reviewer lands with only a note to show for it, unlike
  a `design`, which is blocked.
- A false `file_changed` claim about an untouched `src/logo.png` stands when a
  screenshot is also called `logo.png`. Its `file` is not changed.
- The builder of a retry reads a path relative to the checkout, which does not
  resolve from its worktree. It has the finding's text, not the image.
- The path also holds the run, so a screenshot finding rejected in the follow-up
  ledger is not recognised when a later run reports it again.
- A shortened path that fits two screenshots is reported as it was written.
- With artifacts off there are no recorded outputs, so nothing is shown.

## Alternatives considered
- **Adding the screenshots to `ChangedFiles`**: the prompt would list them as
  part of the diff.
- **Rewriting on any `PathsMatch`**: a finding about a repository file could be
  turned into one about a screenshot that shares its name.
- **Blocking on a blind reviewer**: the diff review is still worth having, and
  adding a screenshot gate would stop projects whose reviewer cannot see.
