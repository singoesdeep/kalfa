package runner

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
	"github.com/singoesdeep/kalfa/internal/review"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Tasks that make a product instead of code (docs/BEYOND-TESTS.md, ADR 0349).
// runTaskAttempts runs them like any other; what differs is here: who does the
// work, the checks on what it left behind, and what its review means.

// maker is the agent that does a task's work, and what it is started with.
type maker struct {
	invoker      agents.Invoker
	systemPrompt string
	// A product task's; zero for a build task.
	output        string
	width, height int
	// A codex researcher's; none for any other agent.
	search types.CodexSearch
}

// taskBuilder is the maker of a build task.
func (r *Runner) taskBuilder() maker {
	return maker{invoker: r.builder, systemPrompt: systemPrompt(r.opts.Config.Agents.Builder)}
}

// outputDir is the absolute directory a command agent puts its files in, ""
// for a build task. An output that says nothing about being a file, neither on
// disk nor by an extension, is a directory: a generator told to write beside
// it would only ever make stray files.
func (w maker) outputDir(dir string) string {
	if w.output == "" {
		return ""
	}
	full := filepath.Join(dir, filepath.FromSlash(w.output))
	info, err := os.Stat(full)
	isDir := err == nil && info.IsDir() ||
		err != nil && (strings.HasSuffix(w.output, "/") || path.Ext(w.output) == "")
	if !isDir {
		full = filepath.Dir(full)
	}
	if abs, err := filepath.Abs(full); err == nil {
		return abs
	}
	return full
}

// productRun is a product task on its way through its attempts. A nil one is
// a build task's, and its methods then have nothing to say.
type productRun struct {
	task     plan.Task
	choice   capability.Choice
	by       maker
	reviewer agents.Invoker
	// What the task's changes are measured against: a commit or a tree.
	base string

	// Set by the citations gate of a research task's attempt; nil before it.
	citations *citationCheck
	// Set by the check after the gates: the product's files, relative to the
	// working tree, and everything the reviewer is given.
	files, reviewed []string
	// Which of reviewed a gate made.
	screenshots []prompts.Screenshot
	// The working tree as the reviewer was given it.
	tree string
	// Set by the review; nil when this attempt has not had one.
	result *review.CriteriaResult
}

// capabilities is what the configured agents can do, detected once a run. An
// interrupted detection found out nothing and is not kept.
func (r *Runner) capabilities() []capability.AgentCaps {
	r.capsMu.Lock()
	defer r.capsMu.Unlock()
	if r.caps == nil {
		caps := capability.Detect(r.ctx, r.opts.Config, r.opts.CapabilityProbe)
		if r.aborted() {
			return caps
		}
		r.caps = caps
	}
	return r.caps
}

// startProduct picks who makes and who reviews the task's product. It is nil
// for a build task. refusal is why the task cannot be tried at all.
func (r *Runner) startProduct(task plan.Task, ctx *taskContext) (p *productRun, refusal string, err error) {
	if !task.IsProduct() {
		return nil, "", nil
	}
	kind := task.KindOrBuild()
	if err := r.opts.Store.SetStatus(task.ID, state.TaskRunning, func(t *state.TaskRecord) { t.Kind = &kind }); err != nil {
		return nil, "", err
	}
	for _, own := range bookkeepingFiles {
		if strings.EqualFold(outputRoot(task), filepath.ToSlash(own)) {
			return nil, "the output `" + outputRoot(task) + "` is a file Kalfa writes itself", nil
		}
	}
	caps := r.capabilities()
	if r.aborted() {
		// What was detected means nothing, and the attempt loop stops at once.
		return nil, "", nil
	}
	choice, pickErr := capability.Pick(r.opts.Config, caps, task)
	if pickErr != nil {
		return nil, strings.ReplaceAll(pickErr.Error(), "\n", "; "), nil
	}
	invoker := func(role string, agent config.Agent) agents.Invoker {
		if r.opts.MakeInvoker != nil {
			return r.opts.MakeInvoker(role)
		}
		return agents.NewAgentInvoker(agent, r.opts.Config.Pricing)
	}
	p = &productRun{task: task, choice: choice, base: "HEAD", reviewer: invoker(choice.ReviewerRole, choice.Reviewer)}
	p.by = maker{
		invoker:      invoker(choice.Role, choice.Producer),
		systemPrompt: systemPrompt(choice.Producer),
		output:       task.ProductPath(),
		search:       choice.ProducerSearch,
	}
	p.by.width, p.by.height = task.Dimensions()
	if !r.opts.Config.Policy.CommitPerTask {
		// The tasks before this one left their work uncommitted; it is not
		// this task's.
		if p.base, err = git.TreeHash(ctx.dir); err != nil {
			return nil, "", err
		}
	}
	return p, "", nil
}

// route is who was chosen, for the attempt's event.
func (p *productRun) route() fields {
	if p == nil {
		return nil
	}
	return fields{}.add("producer", p.by.invoker.Label()).add("producerRole", p.choice.Role).
		add("reviewer", p.reviewer.Label()).add("reviewerRole", p.choice.ReviewerRole)
}

// verdicts is what the review decided, for its event.
func (p *productRun) verdicts() fields {
	if p == nil || p.result == nil {
		return nil
	}
	return fields{}.add("outcome", string(p.result.Outcome)).add("criteria", p.result.Verdicts)
}

// refusesOutput is why nothing may be written to the task's output, or "".
// A link in the way that the repository brought is nobody's to repair. One an
// earlier attempt made is for the agent to undo, but a command is told to
// write to the path whatever is there.
func (p *productRun) refusesOutput(dir string, attempt int) string {
	if p == nil || attempt > 1 && p.by.invoker.Provider() != config.ProviderCommand {
		return ""
	}
	return outputPathProblem(dir, p.task)
}

// outputRoot is the task's product path without the slash that marks a
// directory.
func outputRoot(task plan.Task) string {
	return strings.TrimSuffix(task.ProductPath(), "/")
}

// outputPathProblem is why the product's path is not safe to use, or "": it
// goes through a link, which may lead out of the repository.
func outputPathProblem(dir string, task plan.Task) string {
	root := outputRoot(task)
	kind := "file"
	if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(root))); err == nil && info.IsDir() {
		kind = "directory"
	}
	if _, err := git.CheckedTreePath(dir, filepath.FromSlash(root), kind); err != nil {
		return "the output `" + root + "` is refused: " + err.Error()
	}
	return ""
}

// underOutput is whether file, as git names it, is the output or inside it.
func underOutput(dir, root, file string) bool {
	if file == root || strings.HasPrefix(file, root+"/") {
		return true
	}
	// On a disk that ignores case git may know the path by another spelling.
	if len(file) < len(root) || !strings.EqualFold(file[:len(root)], root) ||
		len(file) > len(root) && file[len(root)] != '/' {
		return false
	}
	a, errA := os.Stat(filepath.Join(dir, filepath.FromSlash(root)))
	b, errB := os.Stat(filepath.Join(dir, filepath.FromSlash(file[:len(root)])))
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func isBookkeeping(file string) bool {
	return slices.ContainsFunc(bookkeepingFiles, func(own string) bool { return filepath.ToSlash(own) == file })
}

// checkProduct is what is wrong with what the attempt left in the working
// tree, or "". After the gates, a check that finds nothing also settles what
// the reviewer is given.
func (r *Runner) checkProduct(ctx *taskContext, p *productRun, afterGates bool, gateResults []types.GateResult) (string, error) {
	dir, root := ctx.dir, outputRoot(p.task)
	p.files, p.reviewed, p.screenshots, p.tree, p.result = nil, nil, nil, "", nil

	changed, err := git.ChangedPaths(dir, p.base)
	if err != nil {
		return "", err
	}
	made := false
	stray := []string{}
	for _, file := range changed {
		switch {
		case isBookkeeping(file):
		case underOutput(dir, root, file):
			made = true
		case underSnapshots(dir, p.task, file):
		default:
			stray = append(stray, file)
		}
	}
	problems := []string{}
	if len(stray) > 0 {
		intro := "These paths were created, changed or deleted outside `" + p.task.ProductPath() + "`, the only place this task may write. " +
			"Undo each one:"
		if afterGates {
			intro = "These paths outside `" + p.task.ProductPath() + "` appeared while the gates ran. Undo each one, and if a gate " +
				"writes them because of something in the product, change that:"
		}
		problems = append(problems, intro+"\n"+pathList(stray))
	}

	files, problem := productFiles(dir, p.task)
	if problem == "" {
		ignored, err := git.IgnoredFiles(dir, root)
		if err != nil {
			return "", err
		}
		ignored = slices.DeleteFunc(ignored, func(file string) bool { return !underOutput(dir, root, file) })
		switch {
		case len(ignored) > 0:
			problem = "git ignores these files, so they would never be committed (see .gitignore):\n" + pathList(ignored)
		case !made:
			problem = "Nothing under `" + p.task.ProductPath() + "` was created or changed."
		}
	}
	if problem != "" {
		if afterGates {
			problem = "After the gates ran: " + problem
		}
		problems = append(problems, problem)
	}
	if afterGates {
		since, err := p.changedSinceCitations(dir)
		if err != nil {
			return "", err
		}
		problems = append(problems, since...)
	}
	if len(problems) > 0 || !afterGates {
		return strings.Join(problems, "\n\n"), nil
	}

	p.files = files
	if p.task.KindOrBuild() == plan.KindDesign {
		for _, g := range gateResults {
			for _, output := range g.Outputs {
				// Artifacts are under the user's checkout, not the worktree.
				full := filepath.Join(r.opts.Cwd, filepath.FromSlash(output))
				if prompts.IsImagePath(output) && exists(full) {
					p.reviewed = append(p.reviewed, full)
					p.screenshots = append(p.screenshots, prompts.NewScreenshot(g.Name, full))
				}
			}
		}
	}
	// After the screenshots: only the first images are attached for codex.
	p.reviewed = append(p.reviewed, files...)
	p.addSnapshots()
	if p.task.KindOrBuild() == plan.KindDesign {
		if !slices.ContainsFunc(p.reviewed, prompts.IsImagePath) {
			return "There is no screenshot to look at. Save one under `" + p.task.ProductPath() +
				"`, or have a gate declare one among its outputs.", nil
		}
	}
	p.tree, err = git.TreeHash(dir)
	return "", err
}

// productFiles is the regular files at or under the task's output, by their
// repository paths, or what is wrong with the output.
func productFiles(dir string, task plan.Task) (files []string, problem string) {
	if problem := outputPathProblem(dir, task); problem != "" {
		return nil, problem
	}
	root := outputRoot(task)
	full := filepath.Join(dir, filepath.FromSlash(root))
	info, err := os.Lstat(full)
	oneFile := task.KindOrBuild() == plan.KindDocument || task.KindOrBuild() == plan.KindResearch
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "The product is missing: there is nothing at `" + task.ProductPath() + "`."
	case err != nil:
		return nil, "The product cannot be read: " + err.Error()
	case info.IsDir() && oneFile:
		return nil, "`" + root + "` is a directory. The product is one markdown file at that path."
	case !info.IsDir() && task.ProductPath() != root:
		return nil, "`" + root + "` is a file. The product goes into a directory of that name."
	}

	content := false
	err = filepath.WalkDir(full, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.EqualFold(d.Name(), ".git") {
			return errors.New("`" + rel + "` makes a repository of its own, whose files would not be committed; remove it")
		}
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if info.IsDir() && !git.IsLink(info) {
			return nil
		}
		// A link would be committed as one: the reviewer would judge what it
		// leads to today, on this machine.
		if git.IsLink(info) || !info.Mode().IsRegular() {
			return errors.New("`" + rel + "` is a link or not a regular file; put the file itself there")
		}
		if isBookkeeping(rel) {
			return nil
		}
		content = content || info.Size() > 0
		files = append(files, rel)
		return nil
	})
	switch {
	case err != nil:
		return nil, "The product cannot be used: " + err.Error()
	case !content:
		return nil, "The product is missing: there is no file with anything in it at `" + task.ProductPath() + "`."
	}
	if len(task.Headings) > 0 {
		text, err := os.ReadFile(full)
		if err != nil {
			return nil, "The product cannot be read: " + err.Error()
		}
		if missing := missingHeadings(string(text), task.Headings); len(missing) > 0 {
			return nil, "`" + root + "` lacks these headings. Each must be a markdown heading, worded exactly so:\n- " +
				strings.Join(missing, "\n- ")
		}
	}
	return files, ""
}

var (
	atxHeading = regexp.MustCompile(`^ {0,3}#{1,6}(?:[ \t]+(.*?))??(?:[ \t]+#+)?[ \t]*$`)
	underline  = regexp.MustCompile(`^ {0,3}(?:=+|-+)[ \t]*$`)
	codeFence  = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
)

// missingHeadings is which of want are not headings of the markdown text, at
// any level. A line in a fenced code block is not a heading.
func missingHeadings(text string, want []string) []string {
	have := map[string]bool{}
	fence, previous := "", ""
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	for _, line := range strings.Split(text, "\n") {
		if m := codeFence.FindStringSubmatch(line); m != nil {
			switch {
			case fence == "":
				fence, previous = m[1], ""
				continue
			case strings.HasPrefix(m[1], fence) && strings.TrimSpace(m[2]) == "":
				fence = ""
				continue
			}
		}
		if fence != "" {
			continue
		}
		if m := atxHeading.FindStringSubmatch(line); m != nil {
			have[strings.TrimSpace(m[1])] = true
			previous = ""
			continue
		}
		if previous != "" && underline.MatchString(line) {
			have[previous] = true
			previous = ""
			continue
		}
		previous = strings.TrimSpace(line)
	}
	missing := []string{}
	for _, heading := range want {
		// A plan may write the heading with its marks.
		if !have[strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(heading), "#"))] {
			missing = append(missing, heading)
		}
	}
	return missing
}

// maxListedPaths keeps a stray directory of thousands out of the prompt.
const maxListedPaths = 50

func pathList(paths []string) string {
	shown := paths[:min(len(paths), maxListedPaths)]
	list := "- " + strings.Join(shown, "\n- ")
	if more := len(paths) - len(shown); more > 0 {
		list += "\n- and " + strconv.Itoa(more) + " more"
	}
	return list
}

// productFeedback is a failed check as the next attempt is told of it.
func productFeedback(problem string) types.Feedback {
	return types.Feedback{Kind: "gate", Source: "product check", Detail: problem}
}

// productFailed records an attempt that failed one of Kalfa's own checks and
// returns the feedback for the next.
func (r *Runner) productFailed(ctx *taskContext, task plan.Task, attempt int, fb types.Feedback, gateResults []types.GateResult,
	record func(state.AttemptOutcome, attemptExtra) error) ([]types.Feedback, error) {
	if err := record(state.OutcomeGateFailed, attemptExtra{gates: gateResults}); err != nil {
		return nil, err
	}
	return r.productRetry(ctx, task, attempt, state.OutcomeGateFailed, fb)
}

// productRetry decides on another attempt with this feedback, or none.
func (r *Runner) productRetry(ctx *taskContext, task plan.Task, attempt int, outcome state.AttemptOutcome,
	fb types.Feedback) ([]types.Feedback, error) {
	feedback := []types.Feedback{fb}
	ctx.lastFeedback = feedback
	return feedback, r.recordDecision(task.ID, attempt, decision{
		Outcome: outcome, Next: retryOrBlock(attempt, r.opts.Config.Policy.MaxAttempts), Reason: &fb.Detail, Evidence: ctx.lastEvidence,
	})
}

// reviewProduct has the product judged against the task's criteria, with what
// invokeReview set up for any review, and keeps the verdicts.
func (r *Runner) reviewProduct(p *productRun, opts review.ReviewOptions) (types.ReviewResult, error) {
	result, err := review.ReviewCriteria(r.ctx, review.CriteriaOptions{
		Reviewer: opts.Reviewer, Task: p.task, Cwd: opts.Cwd, Files: p.reviewed, Screenshots: p.screenshots,
		CanSee: p.choice.ReviewerSees, ImageFlag: p.choice.ReviewerImageFlag, Policy: opts.Policy,
		SystemPrompt: reviewerSystemPrompt(&p.choice.Reviewer),
		Capture:      opts.Capture, OnSpawn: opts.OnSpawn, OnOutput: opts.OnOutput, MaxBudgetUsd: opts.MaxBudgetUsd,
	})
	if err != nil {
		return types.ReviewResult{}, err
	}
	p.result = &result
	verdicts := make([]state.CriterionRecord, len(result.Verdicts))
	for i, v := range result.Verdicts {
		verdicts[i] = state.CriterionRecord{CriterionVerdict: v}
	}
	return result.Review, r.opts.Store.SetStatus(p.task.ID, state.TaskRunning, func(t *state.TaskRecord) { t.Criteria = verdicts })
}

// judgeProduct is what a review that could be read means for the attempt:
// feedback for another one, a reason to block the task at once, or neither
// when the product may land.
func (r *Runner) judgeProduct(ctx *taskContext, task plan.Task, attempt int, p *productRun, rv types.ReviewResult,
	gateResults []types.GateResult, record func(state.AttemptOutcome, attemptExtra) error) (feedback []types.Feedback, block string, err error) {
	unmet, verdicts := 0, []string{}
	for i, v := range p.result.Verdicts {
		if v.Verdict != types.VerdictMet {
			unmet++
		}
		verdicts = append(verdicts, strconv.Itoa(i+1)+". "+v.Criterion+"\n  "+v.Verdict+": "+v.Saw)
	}
	extra := attemptExtra{gates: gateResults, reviewCostUsd: rv.CostUsd, reviewFindings: len(rv.Findings),
		blockingFindings: unmet + len(rv.Blocking)}
	reviewed := types.Feedback{Kind: "review", Source: p.reviewer.Label(), Detail: p.result.Feedback}

	switch p.result.Outcome {
	case review.OutcomePass:
		// The commit takes whatever is in the tree, so it must still be what
		// the reviewer was given. A reviewer may be able to write.
		changed, err := git.ChangedPaths(ctx.dir, p.tree)
		if err != nil {
			return nil, "", err
		}
		changed = slices.DeleteFunc(changed, isBookkeeping)
		if len(changed) == 0 {
			ctx.products = p.files
			return nil, "", nil
		}
		reviewed.Detail = "Every criterion was met, but these paths changed while the reviewer ran, so nobody has reviewed them. " +
			"Undo what does not belong to the product:\n" + pathList(changed)
		fallthrough
	case review.OutcomeRetry:
		if err := record(state.OutcomeReviewFailed, extra); err != nil {
			return nil, "", err
		}
		feedback, err := r.productRetry(ctx, task, attempt, state.OutcomeReviewFailed, reviewed)
		return feedback, "", err
	}
	// A block, and anything this build does not know.
	if err := record(state.OutcomeReviewFailed, extra); err != nil {
		return nil, "", err
	}
	reason := p.result.Reason
	if reason == "" {
		reason = "the review did not pass"
	}
	reviewed.Detail = strings.Join(verdicts, "\n")
	ctx.lastFeedback = []types.Feedback{reviewed}
	return nil, reason, r.recordDecision(task.ID, attempt, decision{
		Outcome: state.OutcomeReviewFailed, Next: "block", Reason: &reason, Evidence: ctx.lastEvidence,
	})
}

// dependencyProducts is what the tasks this one directly depends on made, in
// the order it lists them.
func (r *Runner) dependencyProducts(task plan.Task) []prompts.Product {
	if len(task.Deps) == 0 {
		return nil
	}
	var products []prompts.Product
	tasks := r.currentPlan().Tasks
	r.opts.Store.View(func(run *state.RunRecord) {
		for _, id := range task.Deps {
			i := slices.IndexFunc(tasks, func(t plan.Task) bool { return t.ID == id })
			record, ok := run.Tasks.Get(id)
			if i < 0 || !tasks[i].IsProduct() || !ok || len(record.Products) == 0 {
				continue
			}
			products = append(products, prompts.Product{
				TaskID: id, Title: tasks[i].Title, Kind: tasks[i].KindOrBuild(), Files: record.Products,
			})
		}
	})
	return products
}
