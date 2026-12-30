package runner

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/singoesdeep/kalfa/internal/adr"
	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// artifactsDir is the repo-relative artifact directory of an attempt, or ""
// when artifacts are disabled. The directory is created on demand, so an
// error is the TypeScript's throwing mkdirSync.
func (r *Runner) artifactsDir(taskID string, attempt int) (string, error) {
	store := r.opts.Artifacts
	if store == nil {
		return "", nil
	}
	dir, err := store.AttemptDir(taskID, attempt)
	if err != nil {
		return "", err
	}
	return store.Rel(dir), nil
}

// gateSink is an artifact sink wrapped as a gates.Sink.
func gateSink(sink *state.ArtifactSink) gates.Sink {
	return gates.Sink{Path: sink.Path, Write: sink.Write, Close: func() { sink.Close() }}
}

// gateObserver watches the gates: the command before it runs, both streams
// as they arrive, the exit code and where the full output landed.
//
// A sink that cannot be opened, or a journal event that cannot be written,
// has nowhere to go from inside a gate callback. The first such error is
// kept in *errp, for the caller to return once the gates are done. See ADR
// 0213.
func (r *Runner) gateObserver(ctx *taskContext, taskID string, attempt int, folder string, errp *error) *gates.GateObserver {
	artifacts := r.opts.Artifacts
	started := map[string]time.Time{}
	keep := func(err error) {
		if err != nil && *errp == nil {
			*errp = err
		}
	}
	obs := &gates.GateObserver{
		OnStart: func(gate config.Gate) {
			started[gate.Name] = time.Now()
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseGate)).
				add("name", gate.Name).add("command", gate.Run)
			if sinks, ok := ctx.gateSinks[gate.Name]; ok {
				fs = fs.add("stdoutPath", sinks.Stdout.Path).add("stderrPath", sinks.Stderr.Path)
			}
			keep(r.commandStart(fs))
		},
		OnOutput: func(gate config.Gate, stream, chunk string) {
			r.emit(Event{Type: "output", Fields: fields{}.add("taskId", taskID).add("attempt", attempt).
				add("phase", string(state.PhaseGate)).add("name", gate.Name).add("stream", stream).add("chunk", chunk)})
		},
		Sinks: func(gate config.Gate) *gates.GateSinks {
			if artifacts == nil {
				return nil
			}
			stdout, err := artifacts.Sink(taskID, attempt, folder+"/"+gate.Name+".stdout.log")
			if err != nil {
				keep(err)
				return nil
			}
			stderr, err := artifacts.Sink(taskID, attempt, folder+"/"+gate.Name+".stderr.log")
			if err != nil {
				keep(err)
				return nil
			}
			sinks := &gates.GateSinks{Stdout: gateSink(stdout), Stderr: gateSink(stderr)}
			ctx.gateSinks[gate.Name] = sinks
			return sinks
		},
		OnFinish: func(result types.GateResult) {
			since := time.Now()
			if at, ok := started[result.Name]; ok {
				since = at
			}
			fs := fields{}.add("taskId", taskID).add("attempt", attempt).add("phase", string(state.PhaseGate)).
				add("name", result.Name).add("exitCode", result.ExitCode).add("ok", result.Ok).
				add("durationMs", sinceMs(since)).ptr("stdoutPath", nonEmpty(result.StdoutPath)).
				ptr("stderrPath", nonEmpty(result.StderrPath)).ptr("serveLogPath", nonEmpty(result.ServeLogPath)).
				ptr("startedUnderLoad", result.StartedUnderLoad)
			keep(r.commandEnd(fs))
			// A gate let start on a loaded machine after its bounded wait
			// says so beside its streams (ADR 0333).
			if result.StartedUnderLoad != nil && artifacts != nil {
				_, err := artifacts.Write(taskID, attempt, folder+"/"+result.Name+".load.txt",
					"This gate started under load: it waited policy.gate_load_wait_max_ms for the machine and the machine still read "+
						*result.StartedUnderLoad+".\n")
				keep(err)
			}
		},
	}
	if artifacts != nil {
		obs.ServeLog = func(gate config.Gate) *gates.Sink {
			log, err := artifacts.Sink(taskID, attempt, folder+"/"+gate.Name+"/serve.log")
			if err != nil {
				keep(err)
				return nil
			}
			sink := gateSink(log)
			return &sink
		}
		// An error here fails the gate, so it is not kept for the caller.
		obs.SaveOutput = func(gate config.Gate, rel, src string) (string, error) {
			ref, err := artifacts.SaveOutput(taskID, attempt, folder, gate.Name, rel, src)
			return ref.Path, err
		}
	}
	return obs
}

// gateEvidence is the paths of what a gate left in the artifacts: its
// streams, its server's log, then its declared outputs.
func gateEvidence(g types.GateResult) []string {
	var paths []string
	if g.StdoutPath != nil {
		paths = append(paths, *g.StdoutPath)
	}
	if g.StderrPath != nil {
		paths = append(paths, *g.StderrPath)
	}
	if g.ServeLogPath != nil {
		paths = append(paths, *g.ServeLogPath)
	}
	return append(paths, g.Outputs...)
}

// gateFailure is why a gate failed, for a decision's reason. A gate can fail
// although its command exited 0, when its declared outputs are missing or
// could not be kept; its output then starts with the reason.
func gateFailure(g types.GateResult) string {
	if g.ExitCode == 0 {
		if line := agents.FirstLine(g.Output); line != "" {
			return g.Name + ": " + line
		}
	}
	return g.Name + " exited " + strconv.Itoa(g.ExitCode)
}

// decisionGate is one failed gate as decision.json cites it, in the
// TypeScript literal's key order.
type decisionGate struct {
	Name       string  `json:"name"`
	Command    *string `json:"command,omitempty"`
	ExitCode   int     `json:"exitCode"`
	StdoutPath *string `json:"stdoutPath,omitempty"`
	StderrPath *string `json:"stderrPath,omitempty"`
}

// decision is what an attempt concluded and what happens next. Reason is
// left out when nil, Blocking when nil, Gates when empty.
type decision struct {
	Outcome  state.AttemptOutcome
	Next     string
	Reason   *string
	Blocking []types.ReviewFinding
	Gates    []decisionGate
	Evidence []string
	// Set at landing when the lane's decision records were renumbered: old
	// file -> new file.
	AdrsRenumbered []adr.AdrRenumbering
}

// decisionFile is decision.json, keys in the TypeScript's order: taskId,
// attempt, at, then the decision literal's own keys.
type decisionFile struct {
	TaskID   string                `json:"taskId"`
	Attempt  int                   `json:"attempt"`
	At       string                `json:"at"`
	Outcome  state.AttemptOutcome  `json:"outcome"`
	Next     string                `json:"next"`
	Reason   *string               `json:"reason,omitempty"`
	Blocking []types.ReviewFinding `json:"blocking,omitempty"`
	Gates    []decisionGate        `json:"gates,omitempty"`
	Evidence []string              `json:"evidence"`
	// Left out unless a landing renumbered records.
	AdrsRenumbered []adr.AdrRenumbering `json:"adrsRenumbered,omitempty"`
}

// recordDecision writes decision.json beside the attempt's evidence: the
// missing link between a `retry 2/3` line and the output that caused it.
func (r *Runner) recordDecision(taskID string, attempt int, d decision) error {
	if r.opts.Artifacts == nil {
		return nil
	}
	file := decisionFile{
		TaskID:   taskID,
		Attempt:  attempt,
		At:       jsstr.ISOString(time.Now()),
		Outcome:  d.Outcome,
		Next:     d.Next,
		Reason:   d.Reason,
		Blocking: d.Blocking,
		Gates:    d.Gates,
		// Deduplicated: a gate that both streams to disk and appears in the
		// evidence list would otherwise be cited twice.
		Evidence:       unique(d.Evidence),
		AdrsRenumbered: d.AdrsRenumbered,
	}
	text, err := indentJSON(file)
	if err != nil {
		return err
	}
	_, err = r.opts.Artifacts.Write(taskID, attempt, "decision.json", text+"\n")
	return err
}

// indentJSON is JSON.stringify(v, null, 2).
func indentJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return jsstr.StringifyIndent(raw, "  ")
}

// compactJSON is JSON.stringify(v).
func compactJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return jsstr.Stringify(raw)
}

// captureDiff keeps the diff as the reviewer will see it beside the finding
// it produces: diff.patch and diff.stat.txt. Evidence is worth a lot and not
// worth the run, so a failure is journalled as artifact_failed and the
// attempt goes on.
func (r *Runner) captureDiff(ctx *taskContext, taskID string, attempt int, evidence *[]string) error {
	artifacts := r.opts.Artifacts
	if artifacts == nil {
		return nil
	}
	capture := func() ([]string, error) {
		patch, err := git.PendingDiff(ctx.dir, git.DefaultPendingDiffMaxChars)
		if err != nil {
			return nil, err
		}
		diff, err := artifacts.Write(taskID, attempt, "diff.patch", patch)
		if err != nil {
			return nil, err
		}
		stat, err := git.PendingDiffStat(ctx.dir)
		if err != nil {
			return nil, err
		}
		statRef, err := artifacts.Write(taskID, attempt, "diff.stat.txt", stat+"\n")
		if err != nil {
			return nil, err
		}
		return []string{diff.Path, statRef.Path}, nil
	}
	paths, err := capture()
	if err != nil {
		return r.event("artifact_failed", field("taskId", taskID), field("attempt", attempt),
			field("artifact", "diff"), field("error", err.Error()))
	}
	*evidence = append(*evidence, paths...)
	return nil
}

// toolLine is one line of builder.tools.jsonl: the tool event, then taskId
// and attempt, as `{ ...tool, taskId, attempt }` orders them.
type toolLine struct {
	At      string  `json:"at"`
	Name    string  `json:"name"`
	Detail  *string `json:"detail,omitempty"`
	TaskID  string  `json:"taskId"`
	Attempt int     `json:"attempt"`
}
