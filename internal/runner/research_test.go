package runner

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Research tasks, whose sources are pages of an httptest server.

const (
	researchDoc  = "docs/research/limits.md"
	snapshotsOf1 = "docs/research/sources/T1/"
	rawPage      = "<html><head><title>Limits</title></head><body><p>At most 100 requests a minute.</p></body></html>"
)

// web is the server; it has /limits, a page, and /plan.pdf.
type web struct {
	url    string
	mu     sync.Mutex
	agents []string
}

func newWeb(t *testing.T) *web {
	w := &web{}
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		w.mu.Lock()
		w.agents = append(w.agents, req.UserAgent())
		w.mu.Unlock()
		switch req.URL.Path {
		case "/limits":
			out.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(out, rawPage)
		case "/plan.pdf":
			out.Header().Set("Content-Type", "application/pdf")
			_, _ = io.WriteString(out, "%PDF-1.4\x00\xff")
		default:
			http.NotFound(out, req)
		}
	}))
	t.Cleanup(server.Close)
	w.url = server.URL
	return w
}

func (w *web) userAgents() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.agents)
}

// document is one that passes, about /limits.
func (w *web) document() string {
	return "# Limits\n\nThe limit is 100 a minute [1].\n\n> At most 100 requests a minute. [1]\n\n" +
		"## Sources\n\n[1] Limits — " + w.url + "/limits (retrieved 2026-01-02)\n"
}

func researchTask(kv ...any) map[string]any {
	return task("T1", "limits", append([]any{"kind", "research", "output", researchDoc,
		"criteria", []any{"it names the limit"}}, kv...)...)
}

func researching() map[string]any {
	return map[string]any{
		"builder":    map[string]any{"provider": "claude"},
		"reviewer":   map[string]any{"provider": "codex"},
		"researcher": map[string]any{"provider": "claude"},
	}
}

func newResearchHarness(t *testing.T, repo string, step agentStep, s productSetup) (h productHarness, researcher, reviewer *productAgent) {
	t.Helper()
	researcher = &productAgent{label: "claude:reads", step: step}
	reviewer = &productAgent{label: "codex:judge", step: says("met", "it does", researchDoc)}
	if s.tasks == nil {
		s.tasks = []any{researchTask()}
	}
	if s.stubs == nil {
		s.stubs = map[string]*productAgent{}
	}
	s.stubs["researcher"], s.stubs["reviewer"] = researcher, reviewer
	s.agents, s.policy = researching(), append([]any{"web", true}, s.policy...)
	return newProductHarness(t, repo, s), researcher, reviewer
}

func gateNames(gates []state.GateRecord) []string {
	var names []string
	for _, g := range gates {
		names = append(names, g.Name)
	}
	return names
}

func (h productHarness) events(typ string) []map[string]any {
	var found []map[string]any
	for _, e := range h.journal.Read() {
		if e["type"] == typ {
			found = append(found, e)
		}
	}
	return found
}

func TestResearchLandsWithItsSnapshots(t *testing.T) {
	t.Parallel()
	repo, w := newRunnerRepo(t), newWeb(t)
	// From an earlier run whose task had the same id.
	writeFile(t, filepath.Join(repo, snapshotsOf1, "9.txt"), "old\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "earlier")

	doc := strings.Replace(w.document(), "minute [1].", "minute [1][2].", 1) + "[2] Plan — " + w.url + "/plan.pdf (retrieved 2026-01-02)\n"
	builder := &productAgent{label: "b", step: puts(t, "a.txt", "x\n")}
	h, _, reviewer := newResearchHarness(t, repo,
		puts(t, researchDoc, doc, snapshotsOf1+"1.txt", "forged\n", snapshotsOf1+"own.txt", "forged\n"),
		productSetup{
			tasks: []any{researchTask(), task("T2", "use it", "deps", []any{"T1"}, "review", false)},
			gates: []any{helperGate("ok", "pass")},
			stubs: map[string]*productAgent{"builder": builder},
		})
	h.runner.opts.Version = "1.2.3"
	h.run(t)

	rec := h.expect(t, "T1", state.TaskDone, 1)
	products := []string{researchDoc, snapshotsOf1 + "1.txt", snapshotsOf1 + "2.txt", snapshotsOf1 + "2.pdf"}
	if !reflect.DeepEqual(rec.Products, products) {
		t.Errorf("products = %q", rec.Products)
	}
	files := slices.DeleteFunc(commitFiles(t, repo, rec), isBookkeeping)
	want := append([]string{snapshotsOf1 + "9.txt"}, products...) // 9.txt is deleted
	slices.Sort(files)
	slices.Sort(want)
	if !reflect.DeepEqual(files, want) {
		t.Errorf("the commit holds %q, want %q", files, want)
	}
	snapshot := gitIn(t, repo, "show", *rec.Commit+":"+snapshotsOf1+"1.txt")
	expectContains(t, "the snapshot", snapshot, w.url+"/limits", "At most 100 requests a minute.")
	if strings.Contains(snapshot, "forged") {
		t.Error("the researcher's own file was committed as a snapshot")
	}
	if got := w.userAgents(); !reflect.DeepEqual(got, []string{"kalfa/1.2.3 (+research)", "kalfa/1.2.3 (+research)"}) {
		t.Errorf("user agents = %q", got)
	}

	attempt := rec.Attempts[0]
	if got := gateNames(attempt.Gates); !reflect.DeepEqual(got, []string{"citations", "ok"}) || !attempt.Gates[0].Ok {
		t.Errorf("gates = %+v", attempt.Gates)
	}
	results, _ := h.events("gates_done")[0]["results"].([]any)
	if first, _ := results[0].(map[string]any); len(results) != 2 || first["name"] != "citations" {
		t.Errorf("gates_done has %v", results)
	}
	dir := filepath.Join(repo, filepath.FromSlash(deref(attempt.ArtifactsDir)))
	if got := readText(t, filepath.Join(dir, "sources", "1.txt")); got != rawPage {
		t.Errorf("raw response = %q", got)
	}
	if got := readText(t, filepath.Join(dir, "sources", "2.bin")); got != "%PDF-1.4\x00\xff" {
		t.Errorf("raw pdf = %q", got)
	}
	if deref(attempt.Gates[0].StdoutPath) != deref(attempt.ArtifactsDir)+"/gates/citations.stdout.log" ||
		!existsIn(repo, deref(attempt.Gates[0].StdoutPath)) {
		t.Errorf("stdoutPath = %q", deref(attempt.Gates[0].StdoutPath))
	}
	if strings.Contains(readText(t, filepath.Join(dir, "diff.patch")), snapshotsOf1+"1.txt") {
		t.Error("diff.patch holds a snapshot")
	}

	expectContains(t, "the review prompt", reviewer.prompts[0], "`"+researchDoc+"`", "`"+snapshotsOf1+"1.txt`", "`"+snapshotsOf1+"2.txt`")
	if strings.Contains(reviewer.prompts[0], "2.pdf`") {
		t.Error("the reviewer was given the PDF")
	}
	h.expect(t, "T2", state.TaskDone, 1)
	expectContains(t, "T2's prompt", builder.prompts[0], "`"+researchDoc+"`", "`"+snapshotsOf1+"1.txt`")
}

func TestResearchWithBadCitationsIsRetriedWithEveryProblem(t *testing.T) {
	t.Parallel()
	repo, w := newRunnerRepo(t), newWeb(t)
	bad := strings.Replace(strings.Replace(w.document(), "/limits", "/gone", 1), "# Limits\n", "# Limits\n\nNobody says where this is from.\n", 1)
	h, researcher, reviewer := newResearchHarness(t, repo, inTurn(puts(t, researchDoc, bad), puts(t, researchDoc, w.document())),
		productSetup{gates: []any{helperGate("ok", "pass")}})
	h.run(t)

	rec := h.expect(t, "T1", state.TaskDone, 2)
	first := rec.Attempts[0]
	if first.Outcome != state.OutcomeGateFailed || !reflect.DeepEqual(gateNames(first.Gates), []string{"citations"}) ||
		first.Gates[0].Ok || first.Gates[0].ExitCode != 1 {
		t.Fatalf("first attempt = %+v", first)
	}
	problems := lines(first.Gates[0].Output)
	if len(problems) != 2 {
		t.Fatalf("problems = %q, want two", problems)
	}
	expectContains(t, "the problems", first.Gates[0].Output, "Nobody says where this is from.", w.url+"/gone: HTTP 404")
	expectContains(t, "the retry prompt", researcher.prompts[1], append(problems, "### Failed gate: citations")...)
	if log := readText(t, filepath.Join(repo, filepath.FromSlash(deref(first.Gates[0].StdoutPath)))); log != first.Gates[0].Output+"\n" {
		t.Errorf("the log has %q", log)
	}
	if done := h.events("gates_done"); len(done) != 2 || len(done[0]["results"].([]any)) != 1 {
		t.Errorf("gates_done = %v", done)
	}
	// The configured gate ran for the second attempt only.
	started := slices.DeleteFunc(h.events("command_started"), func(e map[string]any) bool { return e["name"] != "ok" })
	if len(started) != 1 || started[0]["attempt"] != float64(2) {
		t.Errorf("the configured gate started %v", started)
	}
	if reviewer.calls() != 1 {
		t.Errorf("reviews = %d, want 1", reviewer.calls())
	}
}

// Attempts that fail although the citations are right.
func TestResearchChecksAroundTheCitations(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		extra  []string // files the researcher writes besides the document
		gate   map[string]any
		ignore bool
		want   []string
		// The results of the attempt's gates.
		gates []string
	}{
		"another task's snapshots": {extra: []string{"docs/research/sources/T9/1.txt", "x\n"},
			want: []string{"outside `" + researchDoc + "`", "- docs/research/sources/T9/1.txt"}},
		"a gate changes the document": {gate: helperGate("g", "emit", researchDoc), gates: []string{"citations", "g"},
			want: []string{"after the citations were checked", "- " + researchDoc}},
		"a gate changes a snapshot": {gate: helperGate("g", "emit", snapshotsOf1+"1.txt"), gates: []string{"citations", "g"},
			want: []string{"after the citations were checked", "- " + snapshotsOf1 + "1.txt"}},
		"ignored snapshots": {ignore: true, gates: []string{"citations"},
			want: []string{"git ignores these snapshots", "- " + snapshotsOf1 + "1.txt"}},
		"a gate of the user's with the same name fails": {gate: gate("citations", "echo mine && exit 3"), gates: []string{"citations", "citations"},
			want: []string{"GATE (citations):\nmine"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, w := newRunnerRepo(t), newWeb(t)
			if c.ignore {
				writeFile(t, filepath.Join(repo, ".gitignore"), "docs/research/sources/\n")
				gitIn(t, repo, "add", ".")
				gitIn(t, repo, "commit", "-q", "-m", "ignore")
			}
			s := productSetup{policy: []any{"max_attempts", 1}}
			if c.gate != nil {
				s.gates = []any{c.gate}
			}
			h, _, reviewer := newResearchHarness(t, repo, puts(t, append([]string{researchDoc, w.document()}, c.extra...)...), s)
			h.run(t)
			rec := h.expect(t, "T1", state.TaskBlocked, 1)
			attempt := rec.Attempts[0]
			if attempt.Outcome != state.OutcomeGateFailed || !reflect.DeepEqual(gateNames(attempt.Gates), c.gates) {
				t.Errorf("attempt = %+v", attempt)
			}
			expectContains(t, "BLOCKED.md", readText(t, filepath.Join(repo, "BLOCKED.md")), c.want...)
			if reviewer.calls() != 0 {
				t.Error("it was reviewed")
			}
			if len(attempt.Gates) == 2 && deref(attempt.Gates[0].StdoutPath) == deref(attempt.Gates[1].StdoutPath) {
				t.Error("two gates share a log")
			}
		})
	}
}

// git goes on tracking what was once committed although it ignores it now.
func TestResearchSnapshotsThatAreTrackedAlthoughIgnored(t *testing.T) {
	t.Parallel()
	repo, w := newRunnerRepo(t), newWeb(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "docs/research/sources/\n")
	writeFile(t, filepath.Join(repo, snapshotsOf1, "1.txt"), "old\n")
	gitIn(t, repo, "add", "--force", ".")
	gitIn(t, repo, "commit", "-q", "-m", "earlier")
	h, _, _ := newResearchHarness(t, repo, puts(t, researchDoc, w.document()), productSetup{})
	h.run(t)
	rec := h.expect(t, "T1", state.TaskDone, 1)
	expectContains(t, "the committed snapshot", gitIn(t, repo, "show", *rec.Commit+":"+snapshotsOf1+"1.txt"), "At most 100 requests")
}

func TestResearchFetchesNothingWhileWebIsOff(t *testing.T) {
	t.Parallel()
	repo, w := newRunnerRepo(t), newWeb(t)
	var h productHarness
	h, _, _ = newResearchHarness(t, repo, func(n int, prompt string, opts agents.InvokeOptions) types.AgentRun {
		// With web off from the start the task is not even tried.
		h.runner.opts.Config.Policy.Web = nil
		return puts(t, researchDoc, w.document())(n, prompt, opts)
	}, productSetup{})
	h.run(t)
	rec := h.expect(t, "T1", state.TaskBlocked, 1)
	expectContains(t, "the reason", deref(rec.Reason), "policy.web is off")
	if got := w.userAgents(); len(got) != 0 {
		t.Errorf("the server got %d request(s)", len(got))
	}
}

func TestClearSnapshotsRefusesALink(t *testing.T) {
	t.Parallel()
	repo, outside := newRunnerRepo(t), t.TempDir()
	writeFile(t, filepath.Join(outside, "T1", "keep.txt"), "x\n")
	writeFile(t, filepath.Join(repo, researchDoc), "x\n")
	link(t, outside, filepath.Join(repo, "docs", "research", "sources"))
	h, _, _ := newResearchHarness(t, repo, nil, productSetup{})
	problem, err := clearSnapshots(repo, h.runner.plan.Tasks[0])
	if err != nil {
		t.Fatal(err)
	}
	expectContains(t, "the problem", problem, path.Clean(snapshotsOf1), "symbolic link")
	if !exists(filepath.Join(outside, "T1", "keep.txt")) {
		t.Error("a file behind the link was deleted")
	}
}

func TestResearchInAParallelLane(t *testing.T) {
	t.Parallel()
	w := newWeb(t)
	p := parSetup(t, newWorktreeFixture(t), parOptions{
		tasks:    []any{researchTask(), task("T2", "code", "review", false)},
		config:   map[string]any{"agents": researching()},
		policy:   []any{"web", true},
		builder:  &productAgent{label: "b", step: puts(t, "b.txt", "x\n")},
		reviewer: &productAgent{label: "r", step: says("met", "it does", researchDoc)},
	})
	researcher := &productAgent{label: "claude:reads", step: puts(t, researchDoc, w.document())}
	others := p.runner.opts.MakeInvoker
	p.runner.opts.MakeInvoker = func(role string) agents.Invoker {
		if role == "researcher" {
			return researcher
		}
		return others(role)
	}
	p.runner.opts.CapabilityProbe = (&probeStub{}).probe
	p.run(t, nil)

	rec := p.store.Task("T1")
	if rec.Status != state.TaskDone {
		t.Fatalf("T1 = %+v (%s)", rec, deref(rec.Reason))
	}
	if files := commitFiles(t, p.ws.WorkDir, rec); !reflect.DeepEqual(files, []string{researchDoc, snapshotsOf1 + "1.txt"}) {
		t.Errorf("the commit holds %q", files)
	}
	// Landing does not fetch again.
	if got := w.userAgents(); !reflect.DeepEqual(got, []string{"kalfa/dev (+research)"}) {
		t.Errorf("user agents = %q", got)
	}
}
