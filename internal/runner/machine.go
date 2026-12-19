package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/process"
	"github.com/singoesdeep/kalfa/internal/state"
	"github.com/singoesdeep/kalfa/internal/types"
)

// Machine load (HANDOFF H3c, ADR 0314): the run samples memory into
// machine.json, notes a gate that failed on a saturated CPU, and holds a
// new lane (in a run with parallel lanes) or a heavy gate while the machine
// has no room for it; at parallel 1 a heavy gate is held for at most
// policy.gate_load_wait_max_ms and then starts under load (ADR 0333). All of
// it needs Options.MachineProbe; without one the runner reads nothing.

// DefaultMachineSampleInterval is how often a run samples memory for
// machine.json.
const DefaultMachineSampleInterval = 10 * time.Second

// defaultLoadWatchInterval is how often the CPU is read while a gate runs.
const defaultLoadWatchInterval = 2 * time.Second

// loadLimits are policy.min_free_memory_mb and policy.max_cpu_busy.
func loadLimits(p config.Policy) process.Limits {
	return process.Limits{MinFreeMB: p.MinFreeMemoryMB, MaxCPUBusy: p.CPUBusyLimit()}
}

// loadFields are a reading as the journal records it.
func loadFields(fs fields, c process.Check) fields {
	if c.Load.MemKnown {
		fs = fs.add("freeMb", c.Load.FreeMB).add("totalMb", c.Load.TotalMB)
	}
	if c.FloorMB > 0 {
		fs = fs.add("minFreeMb", c.FloorMB)
	}
	if c.Load.CPUKnown {
		fs = fs.add("cpuBusy", roundTo(c.Load.CPUBusy, 3))
	}
	return fs.add("maxCpuBusy", c.MaxCPUBusy).add("reason", c.Reason)
}

func roundTo(f float64, places int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'f', places, 64), 64)
	return v
}

// loadWaiter journals and emits a held start: load_wait when it is first
// held, load_admitted when it ends. kind is "lane" or "gate"; name is the
// gate's. A gate let start because its bounded wait ran out has
// underLoad: true on its load_admitted (ADR 0333). A journal error is kept
// in *errp.
func (r *Runner) loadWaiter(taskID string, attempt int, kind, name string, errp *error) process.Waiter {
	keep := func(err error) {
		if err != nil && *errp == nil {
			*errp = err
		}
	}
	base := func() fields {
		fs := fields{}.add("taskId", taskID)
		if attempt > 0 {
			fs = fs.add("attempt", attempt)
		}
		fs = fs.add("kind", kind)
		if kind == "gate" {
			fs = fs.add("phase", string(state.PhaseGate))
		}
		return fs.str("name", name)
	}
	return process.Waiter{
		OnWait: func(c process.Check) {
			fs := loadFields(base(), c)
			r.emit(Event{Type: "load_wait", Fields: fs})
			keep(r.event("load_wait", fs...))
		},
		OnDone: func(c process.Check, waited time.Duration, admitted bool) {
			fs := base().add("waitedMs", waited.Milliseconds()).add("admitted", admitted)
			if c.UnderLoad {
				fs = fs.add("underLoad", true)
			}
			fs = loadFields(fs, c)
			r.emit(Event{Type: "load_admitted", Fields: fs})
			keep(r.event("load_admitted", fs...))
		},
	}
}

// admitLane is what the lane host calls before it starts a lane for
// taskID: it waits while the machine has no room for one, except for the
// first lane, which never waits (ADR 0314). release ends the lane; ok is
// false when the run was stopped during the wait. With no probe it admits
// at once.
func (r *Runner) admitLane(taskID string) (release func(), ok bool, err error) {
	if r.admission == nil {
		return func() {}, true, nil
	}
	release, ok = r.admission.Lane(r.ctx, r.loadWaiter(taskID, 0, "lane", "", &err))
	return release, ok, err
}

// gateAdmit is a lane's Admit hook for its heavy gates, or nil with no
// probe. With lanes it applies ADR 0314; with none (parallel 1) it holds a
// heavy gate for at most policy.gate_load_wait_max_ms (ADR 0333).
func (r *Runner) gateAdmit(taskID string, attempt int, errp *error) func(context.Context, config.Gate) (bool, string) {
	if r.admission == nil {
		return nil
	}
	return func(ctx context.Context, gate config.Gate) (bool, string) {
		return r.admission.Gate(ctx, r.loadWaiter(taskID, attempt, "gate", gate.Name, errp))
	}
}

// gateLoad watches the CPU while each gate of one attempt runs, so a gate
// that failed on a saturated machine can say so in the retry prompt.
type gateLoad struct {
	r       *Runner
	mu      sync.Mutex
	watches map[string]*loadWatch
	// peaks is each finished gate's busiest CPU reading.
	peaks map[string]float64
}

// watchGates wraps obs so every gate it observes is watched. With no probe
// it returns obs and a nil *gateLoad, whose note is always "".
func (r *Runner) watchGates(obs *gates.GateObserver) (*gates.GateObserver, *gateLoad) {
	if r.opts.MachineProbe == nil {
		return obs, nil
	}
	g := &gateLoad{r: r, watches: map[string]*loadWatch{}, peaks: map[string]float64{}}
	wrapped := *obs
	wrapped.OnStart = func(gate config.Gate) {
		g.mu.Lock()
		g.watches[gate.Name] = r.watchLoad()
		g.mu.Unlock()
		if obs.OnStart != nil {
			obs.OnStart(gate)
		}
	}
	wrapped.OnFinish = func(result types.GateResult) {
		g.mu.Lock()
		w := g.watches[result.Name]
		delete(g.watches, result.Name)
		g.mu.Unlock()
		if w != nil {
			if peak, known := w.stop(); known {
				g.mu.Lock()
				g.peaks[result.Name] = peak
				g.mu.Unlock()
			}
		}
		if obs.OnFinish != nil {
			obs.OnFinish(result)
		}
	}
	return &wrapped, g
}

// note is the retry prompt's load note for a failed gate, or "" when the
// CPU was not saturated while it ran.
func (g *gateLoad) note(name string) string {
	if g == nil {
		return ""
	}
	g.mu.Lock()
	peak, ok := g.peaks[name]
	g.mu.Unlock()
	limits := loadLimits(g.r.opts.Config.Policy)
	if !ok || !limits.Saturated(process.Load{CPUKnown: true, CPUBusy: peak}) {
		return ""
	}
	return "This gate failed while the machine was under load: the CPU was " + process.Percent(peak) +
		" busy while it ran, above policy.max_cpu_busy (" + process.Percent(limits.MaxCPUBusy) + "). " +
		"The failure may be timing-related (a timeout, a race, a slow or flaky test) rather than caused by " +
		"the change. Check whether it is before changing code for it."
}

// loadWatch reads the CPU until stopped and keeps the busiest reading.
type loadWatch struct {
	cancel context.CancelFunc
	done   chan struct{}
	peak   float64
	known  bool
}

func (r *Runner) watchLoad() *loadWatch {
	base := r.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	w := &loadWatch{cancel: cancel, done: make(chan struct{})}
	interval := r.opts.LoadWatchInterval
	if interval <= 0 {
		interval = defaultLoadWatchInterval
	}
	go func() {
		defer close(w.done)
		for {
			load := r.opts.MachineProbe.Sample(ctx)
			if load.CPUKnown && (!w.known || load.CPUBusy > w.peak) {
				w.peak, w.known = load.CPUBusy, true
			}
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return w
}

// stop ends the watch and returns the busiest reading.
func (w *loadWatch) stop() (float64, bool) {
	w.cancel()
	<-w.done
	return w.peak, w.known
}

// machineSample is one reading in machine.json; a figure the platform could
// not read is left out.
type machineSample struct {
	At      string   `json:"at"`
	UsedMb  *uint64  `json:"usedMb,omitempty"`
	FreeMb  *uint64  `json:"freeMb,omitempty"`
	TotalMb *uint64  `json:"totalMb,omitempty"`
	CPUBusy *float64 `json:"cpuBusy,omitempty"`
}

// machinePeak is the sample with the most memory used.
type machinePeak struct {
	UsedMb uint64 `json:"usedMb"`
	At     string `json:"at"`
}

// machineReport is .kalfa/runs/<run-id>/artifacts/machine.json.
type machineReport struct {
	RunID      string          `json:"runId"`
	IntervalMs int64           `json:"intervalMs"`
	Peak       *machinePeak    `json:"peak"`
	Samples    []machineSample `json:"samples"`
}

// machineSampler samples the machine every interval while a run is in
// progress, and rewrites machine.json after every sample, so a run that
// dies still leaves what it saw.
type machineSampler struct {
	probe  process.Probe
	path   string
	report machineReport
	cancel context.CancelFunc
	done   chan struct{}
}

// startMachineSampler starts sampling into the run's machine.json, or
// returns nil without a probe or without artifacts. It samples at once, so
// even a short run has a reading.
func (r *Runner) startMachineSampler() *machineSampler {
	if r.opts.MachineProbe == nil || r.opts.Artifacts == nil {
		return nil
	}
	interval := r.opts.MachineSampleInterval
	if interval <= 0 {
		interval = DefaultMachineSampleInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &machineSampler{
		probe:  r.opts.MachineProbe,
		path:   filepath.Join(r.opts.Artifacts.Dir, "artifacts", "machine.json"),
		report: machineReport{RunID: r.opts.RunID, IntervalMs: interval.Milliseconds(), Samples: []machineSample{}},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	// A resumed run keeps what it saw before it stopped: the peak before a
	// crash is the reading most worth having.
	if data, err := os.ReadFile(s.path); err == nil {
		var before machineReport
		if json.Unmarshal(data, &before) == nil && before.RunID == r.opts.RunID {
			if before.Samples != nil {
				s.report.Samples = before.Samples
			}
			s.report.Peak = before.Peak
		}
	}
	go func() {
		defer close(s.done)
		for {
			s.sample(ctx)
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return s
}

// stop ends the sampling with one last reading and writes machine.json.
// Safe on nil.
func (s *machineSampler) stop() {
	if s == nil {
		return
	}
	s.cancel()
	<-s.done
	s.sample(context.Background())
}

// sample takes one reading and rewrites the file. machine.json is a record
// of the run, not part of it: a failed write is not an error of the run.
func (s *machineSampler) sample(ctx context.Context) {
	load := s.probe.Sample(ctx)
	at := jsstr.ISOString(time.Now())
	m := machineSample{At: at}
	if load.MemKnown {
		used, free, total := load.UsedMB(), load.FreeMB, load.TotalMB
		m.UsedMb, m.FreeMb, m.TotalMb = &used, &free, &total
		if s.report.Peak == nil || used > s.report.Peak.UsedMb {
			s.report.Peak = &machinePeak{UsedMb: used, At: at}
		}
	}
	if load.CPUKnown {
		busy := roundTo(load.CPUBusy, 3)
		m.CPUBusy = &busy
	}
	s.report.Samples = append(s.report.Samples, m)
	data, err := json.MarshalIndent(s.report, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o777); err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, append(data, '\n'), 0o666) != nil {
		return
	}
	_ = os.Rename(tmp, s.path)
}
