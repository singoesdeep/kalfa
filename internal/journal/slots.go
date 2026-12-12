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
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	type line struct {
		At      string  `json:"at"`
		RunID   string  `json:"runId"`
		Type    string  `json:"type"`
		TaskID  string  `json:"taskId"`
		Attempt float64 `json:"attempt"`
		Name    string  `json:"name"`
	}
	var waits []SlotWait
	key := func(w SlotWait) string { return w.TaskID + "\x00" + strconv.Itoa(w.Attempt) + "\x00" + w.Gate }
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		var ev line
		if json.Unmarshal(scanner.Bytes(), &ev) != nil || ev.RunID != runID {
			continue
		}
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
	}
	return waits, scanner.Err()
}
