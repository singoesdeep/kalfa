package panel

import "encoding/json"

// field.go is the port of src/panel/data/field.ts: how every read-API field
// that comes from a file is shaped (ADR 0030):
//
//   - the value, when the file exists and parses;
//   - null, when the file is missing — an empty state, not an error;
//   - { "problem": "<message>" }, when the file exists and cannot be read as
//     what it should be.
//
// A broken file is reported where it belongs, next to the fields that did
// read, so one bad file never turns the whole response into a 500. See ADR
// 0273 for the Go shape.

// Problem is { problem: message }.
type Problem struct {
	Problem string `json:"problem"`
}

// problem is problem(err): the error's message.
func problem(err error) *Problem {
	return &Problem{Problem: err.Error()}
}

// problemText is problem(message) for a message the code writes itself.
func problemText(message string) *Problem {
	return &Problem{Problem: message}
}

// Field is Field<T>: a value, null or a problem. The zero Field is null.
// At most one of Value and Problem is set.
type Field[T any] struct {
	Value   *T
	Problem *Problem
}

// fieldOf is the value v, or null when v is nil.
func fieldOf[T any](v *T) Field[T] {
	return Field[T]{Value: v}
}

// problemField is a Field holding a problem.
func problemField[T any](p *Problem) Field[T] {
	return Field[T]{Problem: p}
}

// IsProblem is isProblem(field).
func (f Field[T]) IsProblem() bool { return f.Problem != nil }

// IsNull reports whether the field is null.
func (f Field[T]) IsNull() bool { return f.Problem == nil && f.Value == nil }

// MarshalJSON writes the value, null or { problem }.
func (f Field[T]) MarshalJSON() ([]byte, error) {
	switch {
	case f.Problem != nil:
		return json.Marshal(f.Problem)
	case f.Value == nil:
		return []byte("null"), nil
	default:
		return json.Marshal(f.Value)
	}
}

// attempt is attempt(fn) for a function whose value is nil when the file is
// missing: anything it returns as an error, or panics with, becomes a
// problem.
func attempt[T any](fn func() (*T, error)) (out Field[T]) {
	defer func() {
		if p := recover(); p != nil {
			out = problemField[T](problem(panicError(p)))
		}
	}()
	v, err := fn()
	if err != nil {
		return problemField[T](problem(err))
	}
	return fieldOf(v)
}

// optional is optional(fn): the value, or nil when fn fails, for facts that
// are optional by nature (git branch, HEAD).
func optional[T any](fn func() (T, error)) (out *T) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	v, err := fn()
	if err != nil {
		return nil
	}
	return &v
}
