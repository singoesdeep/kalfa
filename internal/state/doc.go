// Package state ports the parts of src/state that Kalfa's bookkeeping rests
// on: the `.kalfa` state directory, kept invisible to git (src/state/dir.ts);
// the Redactor that masks secrets in everything Kalfa writes down
// (src/state/redact.ts), and the run record that state.json holds: its types
// (from src/types.ts) and its schema, version stamp and migrations
// (src/state/schema.ts); and StateStore, which owns state.json and writes it
// atomically (src/state/store.ts), with the ancestor chain cost that adds up
// what earlier runs spent (src/state/chain.ts); and the run lock that lets one
// run at a time work in a repository (src/state/lock.ts).
//
// Lengths and offsets that the TypeScript measures in UTF-16 code units are
// measured the same way here, through internal/jsstr.
package state
