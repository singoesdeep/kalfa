package runner

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/research"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// What a research task has besides any other product (docs/RESEARCH.md R3 and
// R4, ADR 0376): Kalfa fetches the sources its document cites, keeps them as
// snapshots beside it, and checks the citations against them.

// citationsGate is the name of the built-in gate's result.
const citationsGate = "citations"

// citationCheck is what the citations gate of one attempt left for the checks
// after the configured gates.
type citationCheck struct {
	// The snapshot files, by their repository paths, in source order.
	files []string
	// The working tree right after the check.
	tree string
}

func isResearch(task plan.Task) bool { return task.KindOrBuild() == plan.KindResearch }

// snapshotRoot is the task's snapshot directory without its slash, "" for a
// task that is no research.
func snapshotRoot(task plan.Task) string {
	return strings.TrimSuffix(task.SnapshotDir(), "/")
}

// underSnapshots is whether file, as git names it, is in the task's own
// snapshot directory.
func underSnapshots(dir string, task plan.Task, file string) bool {
	root := snapshotRoot(task)
	return root != "" && underOutput(dir, root, file)
}

// answersWithDocument is whether the document of the task is its agent's final
// message, which Kalfa writes to the output: a codex researcher is read-only by
// default (ADR 0378).
func (p *productRun) answersWithDocument() bool {
	return p != nil && isResearch(p.task) && p.by.invoker.Provider() == "codex"
}

// writeAnswer writes the agent's final message to the task's output, when that
// is how the document is made. problem is why it cannot be. An empty message
// writes nothing, and the check of the product says what that means.
func (p *productRun) writeAnswer(dir, message string) (problem string) {
	if !p.answersWithDocument() {
		return ""
	}
	if problem := outputPathProblem(dir, p.task); problem != "" {
		return problem
	}
	text := strings.TrimRight(withoutFence(message), " \t\r\n")
	if text == "" {
		return ""
	}
	full := filepath.Join(dir, filepath.FromSlash(outputRoot(p.task)))
	if info, err := os.Lstat(full); err == nil && info.IsDir() {
		return "" // The check of the product says so.
	}
	err := os.MkdirAll(filepath.Dir(full), 0o777)
	if err == nil {
		err = os.WriteFile(full, []byte(text+"\n"), 0o666)
	}
	if err != nil {
		return "Kalfa could not write your final message to `" + outputRoot(p.task) + "`: " + err.Error()
	}
	return ""
}

// withoutFence is the content of a message that is one fenced block, marked as
// markdown or not marked, and any other message as it is.
func withoutFence(message string) string {
	lines := strings.Split(strings.TrimSpace(message), "\n")
	open := codeFence.FindStringSubmatch(strings.TrimRight(lines[0], "\r"))
	if open == nil {
		return message
	}
	switch strings.ToLower(strings.TrimSpace(open[2])) {
	case "", "md", "markdown":
	default:
		return message
	}
	for i, line := range lines[1:] {
		end := codeFence.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if end == nil || !strings.HasPrefix(end[1], open[1]) || strings.TrimSpace(end[2]) != "" {
			continue
		}
		// The first line that closes the block has to be the last.
		if i+2 == len(lines) {
			return strings.Join(lines[1:i+1], "\n")
		}
		break
	}
	return message
}

// clearSnapshots removes the task's snapshot directory, and whatever else has
// its name: none of it is a snapshot that Kalfa made in this attempt. problem
// is why that is not safe.
func clearSnapshots(dir string, task plan.Task) (problem string, err error) {
	root := snapshotRoot(task)
	if root == "" {
		return "", nil
	}
	full := filepath.Join(dir, filepath.FromSlash(root))
	kind := "file"
	if info, err := os.Lstat(full); err == nil && info.IsDir() {
		kind = "directory"
	}
	if _, err := git.CheckedTreePath(dir, filepath.FromSlash(root), kind); err != nil {
		return "Kalfa's directory for the snapshots of the sources, `" + root + "`, is refused: " + err.Error(), nil
	}
	return "", os.RemoveAll(full)
}

// checkCitations fetches the sources of the attempt's document, writes their
// snapshots and checks the citations. The result is nil for a task that is no
// research. block is why the task cannot go on at all.
func (r *Runner) checkCitations(ctx *taskContext, p *productRun, attempt int, taskGates []config.Gate,
	evidence *[]string) (result *types.GateResult, block string, err error) {
	if p == nil || !isResearch(p.task) {
		return nil, "", nil
	}
	policy := r.opts.Config.Policy
	if !policy.WebOn() {
		// startProduct refuses such a task; were that ever to change, nothing
		// may be fetched.
		return nil, "policy.web is off, so Kalfa may not fetch the sources of a research task", nil
	}
	started := time.Now()
	if err := r.phase(p.task.ID, attempt, state.PhaseGate, citationsGate); err != nil {
		return nil, "", err
	}
	text, err := os.ReadFile(filepath.Join(ctx.dir, filepath.FromSlash(outputRoot(p.task))))
	if err != nil {
		return nil, "", err
	}
	doc := research.ParseDocument(string(text))
	version := r.opts.Version
	if version == "" {
		version = "dev"
	}
	fetched := research.Fetch(r.ctx, doc.Sources, research.FetchOptions{
		Rules:         research.HostRules{Allow: policy.WebAllow, Deny: policy.WebDeny},
		MaxTotalBytes: policy.SnapshotByteCap(),
		UserAgent:     "kalfa/" + version + " (+research)",
	})

	check := &citationCheck{}
	snapshots := make([]research.Snapshot, len(fetched))
	for i, source := range fetched {
		snapshots[i] = source.Snapshot
		for _, file := range source.Files {
			name := p.task.SnapshotDir() + file.Name
			full := filepath.Join(ctx.dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
				return nil, "", err
			}
			if err := os.WriteFile(full, file.Content, 0o666); err != nil {
				return nil, "", err
			}
			check.files = append(check.files, name)
		}
		if err := r.keepResponse(p.task.ID, attempt, source, evidence); err != nil {
			return nil, "", err
		}
	}

	problems := doc.Check(snapshots)
	result = &types.GateResult{Name: citationsGate, Ok: len(problems) == 0}
	if result.Ok {
		result.Output = "Every citation has a source, and Kalfa fetched all of them: " + strconv.Itoa(len(fetched)) + "."
	} else {
		result.ExitCode = 1
		result.Output = "- " + strings.Join(problems, "\n- ")
	}
	if r.opts.Artifacts != nil {
		ref, err := r.opts.Artifacts.Write(p.task.ID, attempt, "gates/"+citationsLog(taskGates), result.Output+"\n")
		if err != nil {
			return nil, "", err
		}
		result.StdoutPath = &ref.Path
	}
	// Makes the index match the base. It has the removal of the old snapshots,
	// and one that git tracks although it ignores it would not be added again.
	if _, err := git.ChangedPaths(ctx.dir, p.base); err != nil {
		return nil, "", err
	}
	if check.tree, err = git.TreeHash(ctx.dir); err != nil {
		return nil, "", err
	}
	p.citations = check
	result.DurationMs = float64(sinceMs(started))
	return result, "", nil
}

// citationsLog is the artifact of the gate's output. A configured gate of the
// same name appends its own output to the usual one.
func citationsLog(taskGates []config.Gate) string {
	if slices.ContainsFunc(taskGates, func(g config.Gate) bool { return strings.EqualFold(state.Safe(g.Name), citationsGate) }) {
		return "kalfa-" + citationsGate + ".stdout.log"
	}
	return citationsGate + ".stdout.log"
}

// keepResponse keeps the raw response of a source in the attempt's artifacts.
// Only text can go through the redactor.
func (r *Runner) keepResponse(taskID string, attempt int, source research.Fetched, evidence *[]string) error {
	artifacts := r.opts.Artifacts
	if artifacts == nil || source.Body == nil {
		return nil
	}
	name := strconv.Itoa(source.Snapshot.N)
	if utf8.Valid(source.Body) && bytes.IndexByte(source.Body, 0) < 0 {
		ref, err := artifacts.Write(taskID, attempt, "sources/"+name+".txt", string(source.Body))
		if err != nil {
			return err
		}
		*evidence = append(*evidence, ref.Path)
		return nil
	}
	full, err := artifacts.Path(taskID, attempt, "sources", name+".bin")
	if err != nil {
		return err
	}
	if err := os.WriteFile(full, source.Body, 0o666); err != nil {
		return err
	}
	*evidence = append(*evidence, artifacts.Rel(full))
	return nil
}

// changedSinceCitations is what is wrong with the document and the snapshots
// after the configured gates, one problem each: something changed them after
// they were checked, or git would not commit them.
func (p *productRun) changedSinceCitations(dir string) ([]string, error) {
	if p.citations == nil {
		return nil, nil
	}
	changed, err := git.ChangedPaths(dir, p.citations.tree)
	if err != nil {
		return nil, err
	}
	changed = slices.DeleteFunc(changed, func(file string) bool {
		return !underOutput(dir, outputRoot(p.task), file) && !underSnapshots(dir, p.task, file)
	})
	var problems []string
	if len(changed) > 0 {
		problems = append(problems, "A gate changed these paths after the citations were checked, so what would be committed is not "+
			"what was checked. If the gate does so because of something in the document, change that:\n"+pathList(changed))
	}
	ignored, err := git.IgnoredFiles(dir, snapshotRoot(p.task))
	if err != nil {
		return nil, err
	}
	ignored = slices.DeleteFunc(ignored, func(file string) bool { return !underSnapshots(dir, p.task, file) })
	if len(ignored) > 0 {
		problems = append(problems, "git ignores these snapshots of the sources, so they would never be committed (see .gitignore):\n"+
			pathList(ignored))
	}
	return problems, nil
}

// addSnapshots adds the snapshots to the product's files, and those with text
// to what the reviewer is given.
func (p *productRun) addSnapshots() {
	if p.citations == nil {
		return
	}
	p.files = append(p.files, p.citations.files...)
	for _, file := range p.citations.files {
		if path.Ext(file) == ".txt" {
			p.reviewed = append(p.reviewed, file)
		}
	}
}
