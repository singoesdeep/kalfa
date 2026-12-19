package journal

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strconv"
)

// SlotWait is a lane waiting for one of policy.gate_slots before a heavy
// gate, as the journal records it (ADR 0312).
type SlotWait struct {
	TaskID  string
	Attempt int
	// Gate is the gate's name.
	Gate string
	// Since is the gate_slot_wait event's `at`.
	Since string
}

// SlotWaits reads the journal at path and returns runID's waits for a gate
// slot that have no gate_slot_acquired yet, in the order they started. A
// missing journal has none; a line that does not parse is skipped, as
// `kalfa status --watch` skips it.
func SlotWaits(path, runID string) ([]SlotWait, error) {
	var waits []SlotWait
	key := func(w SlotWait) string { return w.TaskID + "\n" + strconv.Itoa(w.Attempt) + "\n" + w.Gate }
	err := scanRun(path, runID, func(ev waitLine) {
		w := SlotWait{TaskID: ev.TaskID, Attempt: int(ev.Attempt), Gate: ev.Name, Since: ev.At}
		switch ev.Type {
		case "gate_slot_wait":
			waits = append(waits, w)
		case "gate_slot_acquired":
			for i := range waits {
				if key(waits[i]) == key(w) {
					waits = append(waits[:i], waits[i+1:]...)
					break
				}
			}
		case "run_start", "run_end":
			// A resume starts the run's lanes over; an ended run waits for
			// nothing.
			waits = nil
		}
	})
	return waits, err
}

// MachineSlotWait is a heavy gate waiting for one of
// policy.machine_gate_slots, as the journal records it (ADR 0331).
type MachineSlotWait struct {
	TaskID  string
	Attempt int
	// Gate is the gate's name.
	Gate string
	// Since is the machine_slot_wait event's `at`.
	Since string
	// HeldBy names who held the slots when the wait began.
	HeldBy string
}

// MachineSlotWaits is SlotWaits for machine_slot_wait events that have no
// machine_slot_acquired yet.
func MachineSlotWaits(path, runID string) ([]MachineSlotWait, error) {
	var waits []MachineSlotWait
	key := func(w MachineSlotWait) string { return w.TaskID + "\n" + strconv.Itoa(w.Attempt) + "\n" + w.Gate }
	err := scanRun(path, runID, func(ev waitLine) {
		w := MachineSlotWait{TaskID: ev.TaskID, Attempt: int(ev.Attempt), Gate: ev.Name, Since: ev.At, HeldBy: ev.HeldBy}
		switch ev.Type {
		case "machine_slot_wait":
			waits = append(waits, w)
		case "machine_slot_acquired":
			for i := range waits {
				if key(waits[i]) == key(w) {
					waits = append(waits[:i], waits[i+1:]...)
					break
				}
			}
		case "run_start", "run_end":
			waits = nil
		}
	})
	return waits, err
}

// LoadWait is a new lane or a heavy gate held while the machine has no room
// for it, as the journal records it (ADR 0314).
type LoadWait struct {
	TaskID string
	// Attempt is 0 for a lane.
	Attempt int
	// Kind is "lane" or "gate".
	Kind string
	// Gate is the gate's name, "" for a lane.
	Gate string
	// Since is the load_wait event's `at`.
	Since string
	// Reason is what held it, with the numbers.
	Reason string
}

// LoadWaits is SlotWaits for load_wait events that have no load_admitted
// yet.
func LoadWaits(path, runID string) ([]LoadWait, error) {
	var waits []LoadWait
	key := func(w LoadWait) string {
		return w.TaskID + "\n" + strconv.Itoa(w.Attempt) + "\n" + w.Kind + "\n" + w.Gate
	}
	err := scanRun(path, runID, func(ev waitLine) {
		w := LoadWait{TaskID: ev.TaskID, Attempt: int(ev.Attempt), Kind: ev.Kind, Gate: ev.Name, Since: ev.At, Reason: ev.Reason}
		switch ev.Type {
		case "load_wait":
			waits = append(waits, w)
		case "load_admitted":
			for i := range waits {
				if key(waits[i]) == key(w) {
					waits = append(waits[:i], waits[i+1:]...)
					break
				}
			}
		case "run_start", "run_end":
			waits = nil
		}
	})
	return waits, err
}

// waitLine is the part of a journal line the wait readers look at.
type waitLine struct {
	At      string  `json:"at"`
	RunID   string  `json:"runId"`
	Type    string  `json:"type"`
	TaskID  string  `json:"taskId"`
	Attempt float64 `json:"attempt"`
	Name    string  `json:"name"`
	Kind    string  `json:"kind"`
	Reason  string  `json:"reason"`
	HeldBy  string  `json:"heldBy"`
}

// scanRun calls each with every line of runID in the journal at path. A
// missing journal has none; a line that does not parse is skipped.
func scanRun(path, runID string, each func(waitLine)) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		var ev waitLine
		if json.Unmarshal(scanner.Bytes(), &ev) != nil || ev.RunID != runID {
			continue
		}
		each(ev)
	}
	return scanner.Err()
}
