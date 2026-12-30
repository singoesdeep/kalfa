package panel

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"github.com/singoesdeep/kalfa/internal/browser"
	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/doctor"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
)

// data.go is the port of src/panel/data.ts: the read-only API (docs/PANEL.md,
// P2). Everything here is GET, reads local files, calls no agent and spends
// nothing; the doctor route spawns only the CLI probes `kalfa doctor` itself
// runs.
//
// Every field read from a file is the value, null when the file is missing,
// or { problem } when it exists and does not parse (ADR 0030).

// DataDeps are the seams for tests. The zero value is production's.
type DataDeps struct {
	// Clock is the time for routes that need it; the panel Context's
	// clock when nil. No data route reads it.
	Clock Clock
	// Probe is the doctor's CLI version probe; doctor.ProbeCli (which
	// spawns claude and codex) when nil.
	Probe func(ctx context.Context, binary string) (doctor.ProbeResult, error)
	// CapabilityProbe is the doctor's capability probe; the real one, which
	// spawns codex, when nil.
	CapabilityProbe capability.Probe
	// FindBrowser is the doctor's browser lookup, which starts nothing; the
	// real one when nil.
	FindBrowser func() (browser.Browser, error)
	// IsAlive reports whether a pid is running; the real check when nil.
	// The overview route reads it.
	IsAlive func(pid int) bool
	// PollInterval is how often the journal stream looks for appended
	// events; JOURNAL_POLL_MS when zero.
	PollInterval time.Duration
	// KeepAlive is how often the journal stream sends a keep-alive comment;
	// KEEP_ALIVE_MS when zero.
	KeepAlive time.Duration
}

// The journal stream's defaults.
const (
	JOURNAL_POLL_MS = 500 * time.Millisecond
	KEEP_ALIVE_MS   = 15_000 * time.Millisecond
)

var wholeNumber = regexp.MustCompile(`^\d+$`)

// runsBody is GET /api/runs.
type runsBody struct {
	Runs []RunListEntry `json:"runs"`
}

// journalBody is GET /api/journal.
type journalBody struct {
	RunID   *string          `json:"runId"`
	Events  []DescribedEvent `json:"events"`
	Problem *string          `json:"problem"`
}

// queueBody is GET /api/queue.
type queueBody struct {
	Queue Field[QueueView]  `json:"queue"`
	File  Field[plan.Queue] `json:"file"`
}

// contractBody is GET /api/contract.
type contractBody struct {
	Text string `json:"text"`
}

// docsBody is GET /api/docs.
type docsBody struct {
	Docs []DocEntry `json:"docs"`
}

// queryParam is URLSearchParams.get(name): the first value, and false when
// the parameter is absent (null), which is not the same as empty.
func queryParam(q map[string][]string, name string) (string, bool) {
	values, ok := q[name]
	if !ok || len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// DataRoutes is createDataRoutes(ctx, deps).
func DataRoutes(ctx *Context, deps DataDeps) []Route {
	cwd, stateDir := ctx.Cwd, ctx.StateDir
	if deps.Clock == nil {
		deps.Clock = ctx.Clock
	}
	pollInterval := deps.PollInterval
	if pollInterval == 0 {
		pollInterval = JOURNAL_POLL_MS
	}
	keepAlive := deps.KeepAlive
	if keepAlive == 0 {
		keepAlive = KEEP_ALIVE_MS
	}

	// knownRunId is a run id the client named for filtering: only the name
	// of a run directory, the current run included. Absent, it is nil and
	// the route picks its own default.
	knownRunId := func(q map[string][]string) (*string, error) {
		value, ok := queryParam(q, "runId")
		if !ok {
			return nil, nil
		}
		id, err := requireRunId(cwd, stateDir, value)
		if err != nil {
			return nil, err
		}
		return &id, nil
	}

	r := repo{cwd: cwd, stateDir: stateDir}
	ok := func(body any) (Response, error) { return JSON(http.StatusOK, body), nil }

	return []Route{
		{
			Method: GET,
			Path:   "/api/overview",
			Handle: func(Request) (Response, error) { return ok(overview(r, deps.IsAlive)) },
		},
		{
			Method: GET,
			Path:   "/api/auto",
			Handle: func(Request) (Response, error) { return ok(latestChain(r)) },
		},
		{
			Method: GET,
			Path:   "/api/auto/:chainId/report",
			Handle: func(req Request) (Response, error) {
				report, err := autoReport(r, req.Params["chainId"])
				if err != nil {
					return Response{}, err
				}
				return ok(report)
			},
		},
		{
			Method: GET,
			Path:   "/api/queue",
			Handle: func(Request) (Response, error) {
				return ok(queueBody{Queue: latestQueue(r, deps.IsAlive), File: queueFile(r)})
			},
		},
		{
			Method: GET,
			Path:   "/api/plan",
			Handle: func(Request) (Response, error) { return ok(planReport(cwd)) },
		},
		{
			Method: GET,
			Path:   "/api/config",
			Handle: func(Request) (Response, error) { return ok(configReport(cwd)) },
		},
		{
			Method: GET,
			Path:   "/api/doctor",
			Handle: func(req Request) (Response, error) {
				ctx := req.Ctx
				if ctx == nil {
					ctx = context.Background()
				}
				report, err := doctor.RunDoctor(ctx, doctor.DoctorOptions{
					Cwd: cwd, Probe: deps.Probe, CapabilityProbe: deps.CapabilityProbe,
					FindBrowser: deps.FindBrowser,
				})
				if err != nil {
					return Response{}, err
				}
				return ok(report)
			},
		},
		{
			Method: GET,
			Path:   "/api/contract",
			Handle: func(Request) (Response, error) { return ok(contractBody{Text: prompts.AutonomyContract}) },
		},
		{
			Method: GET,
			Path:   "/api/runs",
			Handle: func(Request) (Response, error) {
				runs, err := listRuns(cwd, stateDir)
				if err != nil {
					return Response{}, err
				}
				return JSON(http.StatusOK, runsBody{Runs: runs}), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/runs/:runId",
			Handle: func(req Request) (Response, error) {
				runID, err := requireRunId(cwd, stateDir, req.Params["runId"])
				if err != nil {
					return Response{}, err
				}
				detail, err := runDetail(cwd, stateDir, runID)
				if err != nil {
					return Response{}, err
				}
				return JSON(http.StatusOK, detail), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/runs/:runId/artifact",
			Handle: func(req Request) (Response, error) {
				runID, err := requireRunId(cwd, stateDir, req.Params["runId"])
				if err != nil {
					return Response{}, err
				}
				rel, _ := queryParam(req.Query, "path")
				body, err := readArtifact(cwd, stateDir, runID, rel)
				if err != nil {
					return Response{}, err
				}
				return JSON(http.StatusOK, body), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/runs/:runId/product",
			Handle: func(req Request) (Response, error) {
				runID, err := requireRunId(cwd, stateDir, req.Params["runId"])
				if err != nil {
					return Response{}, err
				}
				task, _ := queryParam(req.Query, "task")
				path, _ := queryParam(req.Query, "path")
				return readProduct(cwd, stateDir, runID, task, path)
			},
		},
		{
			Method: GET,
			Path:   "/api/journal",
			Handle: func(req Request) (Response, error) {
				after := 0.0
				if raw, ok := queryParam(req.Query, "after"); ok && raw != "" {
					if !wholeNumber.MatchString(raw) {
						return Response{}, &HttpError{Status: 400, Code: "bad_request", Message: "`after` must be a whole number"}
					}
					after = jsstr.Number(raw)
				}
				runID, err := knownRunId(req.Query)
				if err != nil {
					return Response{}, err
				}
				if runID == nil {
					// No run named: the current run's events, or every event
					// when there is no readable current run.
					if current := currentRun(cwd, stateDir); current.Value != nil {
						runID = &current.Value.RunID
					}
				}
				read := readJournal(cwd, stateDir)
				events := []DescribedEvent{}
				for _, e := range read.Events {
					if float64(e.Seq) > after && (runID == nil || e.runID() == *runID) {
						events = append(events, e)
					}
				}
				return JSON(http.StatusOK, journalBody{RunID: runID, Events: events, Problem: read.Problem}), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/journal/stream",
			Stream: true,
			Handle: func(req Request) (Response, error) {
				runID, err := knownRunId(req.Query)
				if err != nil {
					return Response{}, err
				}
				// What is in the journal now is history: read it before the
				// stream opens, so an event appended once the client sees
				// the stream open is sent, not counted as history.
				follower := newJournalFollower(StreamOptions{
					Cwd:          cwd,
					StateDir:     stateDir,
					RunID:        runID,
					PollInterval: pollInterval,
					KeepAlive:    keepAlive,
				})
				return SSE(func(stream *SSEStream) error {
					follower.follow(stream)
					return nil
				}), nil
			},
		},
		{
			Method: GET,
			Path:   "/api/findings",
			Handle: func(Request) (Response, error) {
				body, err := findingsReport(cwd, stateDir)
				if err != nil {
					return Response{}, err
				}
				return ok(body)
			},
		},
		{
			Method: GET,
			Path:   "/api/docs",
			Handle: func(Request) (Response, error) {
				docs, err := listDocs(cwd, currentRun(cwd, stateDir))
				if err != nil {
					return Response{}, err
				}
				return ok(docsBody{Docs: docs})
			},
		},
		{
			Method: GET,
			Path:   "/api/docs/file",
			Handle: func(req Request) (Response, error) {
				root, _ := queryParam(req.Query, "root")
				path, _ := queryParam(req.Query, "path")
				body, err := readDoc(cwd, currentRun(cwd, stateDir), root, path)
				if err != nil {
					return Response{}, err
				}
				return ok(body)
			},
		},
	}
}
