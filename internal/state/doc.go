// Package state ports the parts of src/state that Kalfa's bookkeeping rests
// on: the `.kalfa` state directory, kept invisible to git (src/state/dir.ts),
// and the Redactor that masks secrets in everything Kalfa writes down
// (src/state/redact.ts).
//
// Lengths and offsets that the TypeScript measures in UTF-16 code units are
// measured the same way here, through internal/jsstr.
package state
