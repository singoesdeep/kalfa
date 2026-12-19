package process

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Machine-wide gate slots (policy.machine_gate_slots, ADR 0331). Every Kalfa
// process of the user on this machine shares the files slot-<i>.lock in one
// directory. A heavy gate runs only while its process holds an OS file lock
// on one of them (LockFileEx on Windows, flock elsewhere), so at most that
// many heavy gates run at once across every repository and run. The OS drops
// a lock when its holder dies, so nothing goes stale and nothing needs
// cleaning up.

const (
	// GateSlotDirEnv overrides the directory the slot files live in.
	GateSlotDirEnv = "KALFA_GATE_SLOT_DIR"
	// InGateSlotEnv is set in the environment of a gate that holds a
	// machine-wide slot, to the slot's lock file. A Kalfa started under it
	// (a test suite that runs Kalfa, inside a Kalfa gate) takes no slot: its
	// gates are part of the gate that already holds one, and waiting for
	// that slot would wait for itself.
	InGateSlotEnv = "KALFA_IN_GATE_SLOT"
	// DefaultGateSlotRetry is how often a waiter tries the slots again.
	DefaultGateSlotRetry = time.Second
)

// GateSlotHolder is the holder record written next to a held slot's lock
// file (slot-<i>.json), so a waiter can say who it waits for. It is a
// courtesy: it can be missing, half-written or left over from a holder that
// died, and nothing decides anything on it.
type GateSlotHolder struct {
	PID       int    `json:"pid"`
	Repo      string `json:"repo"`
	RunID     string `json:"runId"`
	TaskID    string `json:"taskId"`
	Gate      string `json:"gate"`
	StartedAt string `json:"startedAt"`
}

// MachineGateSlots is the machine-wide pool: N lock files in Dir.
type MachineGateSlots struct {
	Dir string
	N   int
	// Retry is how often Acquire tries again; 0 is DefaultGateSlotRetry.
	Retry time.Duration
}

// GateSlotDir is where the machine-wide slots live: GateSlotDirEnv when
// set, else os.UserCacheDir()/kalfa/gate-slots.
func GateSlotDir() (string, error) {
	if dir := os.Getenv(GateSlotDirEnv); dir != "" {
		return dir, nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "kalfa", "gate-slots"), nil
}

// NewMachineGateSlots is the pool a run uses for policy.machine_gate_slots
// n. It is nil, taking nothing, when n is 0 or below, when this process runs
// inside a gate that already holds a slot (InGateSlotEnv), or when there is
// no directory for the slots.
func NewMachineGateSlots(n int) *MachineGateSlots {
	if n <= 0 || InsideGate() {
		return nil
	}
	dir, err := GateSlotDir()
	if err != nil {
		return nil
	}
	return &MachineGateSlots{Dir: dir, N: n}
}

// InsideGate is whether this process runs inside a Kalfa gate that holds a
// machine-wide slot (InGateSlotEnv). Such a run is already the heavy gate:
// it takes no machine slot, and its own gates do not wait on the machine's
// load at parallel 1 (ADR 0333).
func InsideGate() bool { return os.Getenv(InGateSlotEnv) != "" }

// Size is how many slots the pool has.
func (m *MachineGateSlots) Size() int { return m.N }

// GateSlot is a held slot. Release gives it back.
type GateSlot struct {
	f      *os.File
	path   string
	holder string
}

// Path is the held slot's lock file.
func (s *GateSlot) Path() string { return s.path }

// Release removes the holder record and unlocks the slot. Closing the file
// would drop the lock too; unlocking first says so plainly.
func (s *GateSlot) Release() {
	if s == nil || s.f == nil {
		return
	}
	_ = os.Remove(s.holder)
	_ = unlockFile(s.f)
	_ = s.f.Close()
	s.f = nil
}

func (m *MachineGateSlots) lockPath(i int) string {
	return filepath.Join(m.Dir, "slot-"+strconv.Itoa(i)+".lock")
}

func (m *MachineGateSlots) holderPath(i int) string {
	return filepath.Join(m.Dir, "slot-"+strconv.Itoa(i)+".json")
}

// TryAcquire takes the first free slot without waiting, writing holder's
// record next to it. It returns nil and no error when no slot is free and
// at least one is held by someone, and an error only when every slot failed
// for another reason.
func (m *MachineGateSlots) TryAcquire(holder GateSlotHolder) (*GateSlot, error) {
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return nil, err
	}
	var firstErr error
	held := false
	for i := 0; i < m.N; i++ {
		path := m.lockPath(i)
		// os.OpenFile's handle is not inherited by children (close-on-exec,
		// or not inheritable on Windows): a gate's processes must not keep
		// the lock alive after its holder has gone.
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		locked, err := lockFile(f)
		if err != nil || !locked {
			_ = f.Close()
			if err == nil {
				held = true
			} else if firstErr == nil {
				firstErr = err
			}
			continue
		}
		slot := &GateSlot{f: f, path: path, holder: m.holderPath(i)}
		if data, err := json.Marshal(holder); err == nil {
			_ = os.WriteFile(slot.holder, data, 0o644)
		}
		return slot, nil
	}
	if held {
		return nil, nil
	}
	return nil, firstErr
}

// Holders reads the holder records of the slots that are held now, for a
// waiter to name. A slot whose record cannot be read gives a zero record.
func (m *MachineGateSlots) Holders() []GateSlotHolder {
	holders := make([]GateSlotHolder, 0, m.N)
	for i := 0; i < m.N; i++ {
		var h GateSlotHolder
		if data, err := os.ReadFile(m.holderPath(i)); err == nil {
			_ = json.Unmarshal(data, &h)
		}
		holders = append(holders, h)
	}
	return holders
}

// ErrNoGateSlot is Acquire's error when no slot could be locked for a
// reason other than another holder, such as an unwritable directory.
var ErrNoGateSlot = errors.New("no machine-wide gate slot could be locked")

// Acquire takes a slot, waiting while every slot is held. When it has to
// wait, onWait is called once first with the holders' records; it is not
// called when a slot is free at once. It returns ctx's error, holding
// nothing, when ctx is done first. An error that is not about a holder (the
// directory cannot be created, a lock call fails) is returned at once,
// wrapped in ErrNoGateSlot, so a broken slot directory cannot hold a run.
func (m *MachineGateSlots) Acquire(ctx context.Context, holder GateSlotHolder, onWait func([]GateSlotHolder)) (*GateSlot, bool, error) {
	slot, err := m.TryAcquire(holder)
	if slot != nil {
		return slot, false, nil
	}
	if err != nil {
		return nil, false, errors.Join(ErrNoGateSlot, err)
	}
	if onWait != nil {
		onWait(m.Holders())
	}
	retry := m.Retry
	if retry <= 0 {
		retry = DefaultGateSlotRetry
	}
	ticker := time.NewTicker(retry)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, true, ctx.Err()
		case <-ticker.C:
		}
		slot, err := m.TryAcquire(holder)
		if slot != nil {
			return slot, true, nil
		}
		if err != nil {
			return nil, true, errors.Join(ErrNoGateSlot, err)
		}
	}
}

// String names a holder for a person: "gate test of task T1 in C:\repo
// (run R, pid 123)", or "an unknown holder" when its record could not be
// read.
func (h GateSlotHolder) String() string {
	if h.Repo == "" && h.Gate == "" && h.PID == 0 {
		return "an unknown holder"
	}
	s := "gate " + h.Gate
	if h.TaskID != "" {
		s += " of task " + h.TaskID
	}
	s += " in " + h.Repo + " ("
	if h.RunID != "" {
		s += "run " + h.RunID + ", "
	}
	return s + "pid " + strconv.Itoa(h.PID) + ")"
}

// DescribeGateSlotHolders names every holder, "; " between them.
func DescribeGateSlotHolders(holders []GateSlotHolder) string {
	s := ""
	for i, h := range holders {
		if i > 0 {
			s += "; "
		}
		s += h.String()
	}
	if s == "" {
		return "an unknown holder"
	}
	return s
}
