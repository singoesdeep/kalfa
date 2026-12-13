package config

import (
	"math"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// parser collects issues in zod's traversal order.
type parser struct {
	issues []validation.Issue
}

func (p *parser) add(issue validation.Issue) { p.issues = append(p.issues, issue) }

// object is one strict zod object being parsed: its decoded fields, its path
// and the status merged from every field so far.
type object struct {
	p      *parser
	m      map[string]any
	path   []string
	status validation.Status
}

// openObject checks that v is an object. A non-object is zod's invalid_type
// issue and aborts the value.
func (p *parser) openObject(v any, path []string) (*object, bool) {
	m, ok := validation.AsObject(v)
	if !ok {
		p.add(validation.InvalidType(path, "object", validation.Kind(v)))
		return nil, false
	}
	return &object{p: p, m: m, path: path}, true
}

// close reports the keys a strict object does not know, after every field,
// as zod does, and returns the object's status.
func (o *object) close(known []string) validation.Status {
	if unknown := validation.UnknownKeys(o.m, known); len(unknown) > 0 {
		o.p.add(validation.UnrecognizedKeys(o.path, unknown))
		o.status = o.status.Merge(validation.Dirty)
	}
	return o.status
}

// get returns a field and whether it is present (not undefined). A YAML null
// is present: zod only applies a default or accepts an optional for undefined.
func (o *object) get(key string) (any, []string, bool) {
	v, ok := o.m[key]
	return v, validation.Join(o.path, key), ok
}

func (o *object) merge(s validation.Status) { o.status = o.status.Merge(s) }

func (o *object) fail(issue validation.Issue) {
	o.p.add(issue)
	o.status = o.status.Merge(validation.Aborted)
}

// numberChecks are a z.number()'s checks, which zod runs in declaration
// order; every schema here declares int()/finite() before its bound.
type numberChecks struct {
	integer   bool
	finite    bool
	hasMin    bool
	min       float64
	inclusive bool
	// hasMax is a .max() (maxInclusive) or .lt(), checked after the minimum.
	hasMax       bool
	max          float64
	maxInclusive bool
}

var (
	positive    = numberChecks{hasMin: true, min: 0}
	nonnegative = numberChecks{hasMin: true, min: 0, inclusive: true}
)

func atLeast(n float64) numberChecks { return numberChecks{hasMin: true, min: n, inclusive: true} }

func (c numberChecks) int() numberChecks { c.integer = true; return c }

// number parses a present value as a z.number() with checks.
func (p *parser) number(v any, path []string, c numberChecks) (float64, validation.Status) {
	if validation.Kind(v) != "number" {
		p.add(validation.InvalidType(path, "number", validation.Kind(v)))
		return 0, validation.Aborted
	}
	f, _ := validation.Number(v)
	status := validation.Valid
	if c.integer && (math.IsInf(f, 0) || f != math.Trunc(f)) {
		p.add(validation.NotInteger(path))
		status = validation.Dirty
	}
	if c.finite && math.IsInf(f, 0) {
		p.add(validation.NumberNotFinite(path))
		status = validation.Dirty
	}
	if c.hasMin && (f < c.min || (!c.inclusive && f == c.min)) {
		p.add(validation.NumberTooSmall(path, c.min, c.inclusive))
		status = validation.Dirty
	}
	if c.hasMax && (f > c.max || (!c.maxInclusive && f == c.max)) {
		p.add(validation.NumberTooBig(path, c.max, c.maxInclusive))
		status = validation.Dirty
	}
	return f, status
}

// toInt converts a number that passed an int() check. A value that failed it
// only reaches a Config that Parse does not return.
func toInt(f float64) int {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return 0
	}
	return int(f)
}

// string parses a present value as z.string(), with .min(minLen) when
// minLen > 0.
func (p *parser) string(v any, path []string, minLen int) (string, validation.Status) {
	s, ok := v.(string)
	if !ok {
		p.add(validation.InvalidType(path, "string", validation.Kind(v)))
		return "", validation.Aborted
	}
	if minLen > 0 && validation.StringLength(s) < minLen {
		p.add(validation.StringTooShort(path, minLen))
		return s, validation.Dirty
	}
	return s, validation.Valid
}

func (p *parser) boolean(v any, path []string) (bool, validation.Status) {
	b, ok := v.(bool)
	if !ok {
		p.add(validation.InvalidType(path, "boolean", validation.Kind(v)))
		return false, validation.Aborted
	}
	return b, validation.Valid
}

func (p *parser) enum(v any, path []string, options []string) (string, validation.Status) {
	s, ok := v.(string)
	if ok {
		for _, o := range options {
			if s == o {
				return s, validation.Valid
			}
		}
	}
	p.add(validation.InvalidEnum(path, options, v))
	return "", validation.Aborted
}

// array parses a present value as z.array(item), with .min(minItems) when
// minItems > 0. The result is never nil, so an empty array stays [].
func array[T any](p *parser, v any, path []string, minItems int, item func(any, []string) (T, validation.Status)) ([]T, validation.Status) {
	items, ok := v.([]any)
	if !ok {
		p.add(validation.InvalidType(path, "array", validation.Kind(v)))
		return nil, validation.Aborted
	}
	status := validation.Valid
	// zod checks the length before it parses the items.
	if minItems > 0 && len(items) < minItems {
		p.add(validation.ArrayTooShort(path, minItems))
		status = validation.Dirty
	}
	out := make([]T, 0, len(items))
	for i, raw := range items {
		value, s := item(raw, validation.Join(path, validation.Index(i)))
		status = status.Merge(s)
		out = append(out, value)
	}
	return out, status
}

func (p *parser) strings(v any, path []string, minItems, minLen int) ([]string, validation.Status) {
	return array(p, v, path, minItems, func(item any, at []string) (string, validation.Status) {
		return p.string(item, at, minLen)
	})
}

// Field helpers: each reads one key of an object, applies its default or
// leaves an optional unset when the key is absent, and merges the status.

func (o *object) str(key string, minLen int, def string) string {
	v, path, ok := o.get(key)
	if !ok {
		return def
	}
	s, st := o.p.string(v, path, minLen)
	o.merge(st)
	return s
}

func (o *object) optStr(key string, minLen int) *string {
	v, path, ok := o.get(key)
	if !ok {
		return nil
	}
	s, st := o.p.string(v, path, minLen)
	o.merge(st)
	return &s
}

func (o *object) boolean(key string, def bool) bool {
	v, path, ok := o.get(key)
	if !ok {
		return def
	}
	b, st := o.p.boolean(v, path)
	o.merge(st)
	return b
}

func (o *object) optBool(key string) *bool {
	v, path, ok := o.get(key)
	if !ok {
		return nil
	}
	b, st := o.p.boolean(v, path)
	o.merge(st)
	return &b
}

func (o *object) enum(key string, options []string, def string) string {
	v, path, ok := o.get(key)
	if !ok {
		return def
	}
	s, st := o.p.enum(v, path, options)
	o.merge(st)
	return s
}

// num returns the parsed number as a float64, the value superRefine sees.
func (o *object) num(key string, c numberChecks, def float64) float64 {
	v, path, ok := o.get(key)
	if !ok {
		return def
	}
	f, st := o.p.number(v, path, c)
	o.merge(st)
	return f
}

func (o *object) optNum(key string, c numberChecks) *float64 {
	v, path, ok := o.get(key)
	if !ok {
		return nil
	}
	f, st := o.p.number(v, path, c)
	o.merge(st)
	return &f
}

func (o *object) integer(key string, c numberChecks, def int) int {
	return toInt(o.num(key, c.int(), float64(def)))
}

func (o *object) optInt(key string, c numberChecks) *int {
	f := o.optNum(key, c.int())
	if f == nil {
		return nil
	}
	n := toInt(*f)
	return &n
}

// strs is a z.array(z.string()) field with a default.
func (o *object) strs(key string, minItems, minLen int, def []string) []string {
	v, path, ok := o.get(key)
	if !ok {
		return append([]string{}, def...)
	}
	s, st := o.p.strings(v, path, minItems, minLen)
	o.merge(st)
	return s
}

// optStrs is an optional z.array(z.string()) field: nil when absent.
func (o *object) optStrs(key string, minItems, minLen int) []string {
	v, path, ok := o.get(key)
	if !ok {
		return nil
	}
	s, st := o.p.strings(v, path, minItems, minLen)
	o.merge(st)
	if s == nil {
		// A non-array value: keep "present" distinguishable from absent.
		s = []string{}
	}
	return s
}
