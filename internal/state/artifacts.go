package state

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ArtifactStore ports src/state/artifacts.ts: per-attempt evidence, at a path
// you can predict without reading any code:
//
//	.kalfa/runs/<run-id>/artifacts/<task>/<attempt>/
//	  builder.stdout.log      what the worker's CLI actually printed
//	  builder.stderr.log
//	  builder.prompt.md       opt-in: may contain repository content
//	  builder.tools.jsonl     tool/command activity, when the vendor reports it
//	  gates/<name>.stdout.log
//	  gates/<name>.stderr.log
//	  gates/<name>/serve.log  what the server of a gate with serve printed
//	  gates/<name>/outputs/   the files the gate declared as its outputs
//	  review.raw.txt          the reviewer's untruncated response
//	  review.findings.json    the parsed findings, all severities
//	  diff.patch / diff.stat.txt
//	  decision.json           what this attempt did next, and why
//
// The point is a stable answer to "where is the complete, untruncated
// evidence?" — one that a terminal line, a journal event and a bug report can
// all cite. Everything Kalfa's own summaries truncate is written here in full.
//
// Everything passes through the redactor on the way to disk, except a gate
// output that is not text (see SaveOutput).
type ArtifactStore struct {
	// Dir is the run directory, `<cwd>/<stateDir>/runs/<runID>`.
	Dir      string
	cwd      string
	redactor *Redactor
}

// ArtifactRef cites an artifact.
type ArtifactRef struct {
	// Path is repo-relative, forward slashes — safe to print and to paste.
	Path     string
	Redacted bool
	// Bytes is set by a sink's Close and nil otherwise.
	Bytes *int
}

// NewArtifactStore builds the store for one run, creating its run directory.
// A nil redactor means NewRedactor(nil, os.Environ()) and an empty stateDir
// means StateDir, the TypeScript defaults.
func NewArtifactStore(cwd, runID string, redactor *Redactor, stateDir string) (*ArtifactStore, error) {
	if redactor == nil {
		redactor = NewRedactor(nil, os.Environ())
	}
	if stateDir == "" {
		stateDir = StateDir
	}
	dir, err := RunDir(cwd, runID, stateDir)
	if err != nil {
		return nil, err
	}
	return &ArtifactStore{Dir: dir, cwd: cwd, redactor: redactor}, nil
}

// AttemptDir returns the absolute path of an attempt's directory, created on
// demand.
func (s *ArtifactStore) AttemptDir(taskID string, attempt int) (string, error) {
	dir := filepath.Join(s.Dir, "artifacts", Safe(taskID), strconv.Itoa(attempt))
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	return dir, nil
}

// Path returns the absolute path for a named artifact, with its parent
// directory created.
func (s *ArtifactStore) Path(taskID string, attempt int, parts ...string) (string, error) {
	dir, err := s.AttemptDir(taskID, attempt)
	if err != nil {
		return "", err
	}
	elems := []string{dir}
	for _, part := range parts {
		elems = append(elems, Safe(part))
	}
	full := filepath.Join(elems...)
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		return "", err
	}
	return full, nil
}

// Write writes an artifact and returns its repo-relative path, for citing.
func (s *ArtifactStore) Write(taskID string, attempt int, name, content string) (ArtifactRef, error) {
	full, err := s.Path(taskID, attempt, strings.Split(name, "/")...)
	if err != nil {
		return ArtifactRef{}, err
	}
	result := s.redactor.Redact(content)
	if err := os.WriteFile(full, []byte(result.Text), 0o666); err != nil {
		return ArtifactRef{}, err
	}
	return ArtifactRef{Path: s.Rel(full), Redacted: result.Redacted}, nil
}

// SaveOutput copies src, a file a gate declared as its output, to
// <folder>/<gate>/outputs/<rel> in the attempt's artifacts, replacing what is
// there. The gate name becomes path parts as it does for Sink. rel is the
// file's forward-slash path in the worktree and is kept as it is: Safe would
// make one name of two. A rel that leads outside the outputs directory is
// refused instead.
//
// Text, meaning valid UTF-8 without a NUL byte, goes through the redactor
// like every other artifact. Anything else is copied byte for byte: the
// redactor works on text, and Write would corrupt a screenshot. A secret
// inside such a file is therefore not masked.
func (s *ArtifactStore) SaveOutput(taskID string, attempt int, folder, gate, rel, src string) (ArtifactRef, error) {
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) || filepath.Clean(local) == "." {
		return ArtifactRef{}, fmt.Errorf("output path %q is not inside the worktree", rel)
	}
	parts := append([]string{folder}, strings.Split(gate, "/")...)
	outputs, err := s.Path(taskID, attempt, append(parts, "outputs")...)
	if err != nil {
		return ArtifactRef{}, err
	}
	content, err := os.ReadFile(src)
	if err != nil {
		return ArtifactRef{}, err
	}
	redacted := false
	if utf8.Valid(content) && bytes.IndexByte(content, 0) < 0 {
		result := s.redactor.Redact(string(content))
		content, redacted = []byte(result.Text), result.Redacted
	}
	full := filepath.Join(outputs, local)
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		return ArtifactRef{}, err
	}
	if err := os.WriteFile(full, content, 0o666); err != nil {
		return ArtifactRef{}, err
	}
	return ArtifactRef{Path: s.Rel(full), Redacted: redacted}, nil
}

// ArtifactSink is an append-only sink for output that arrives in chunks.
type ArtifactSink struct {
	// Path is repo-relative, forward slashes.
	Path     string
	store    *ArtifactStore
	full     string
	file     *os.File
	redacted bool
	bytes    int
}

// Sink returns an append-only sink for output that arrives in chunks.
//
// Streaming rather than buffering is the difference between having a
// transcript and not: a builder that is killed, hangs, or takes the whole
// process down with it still leaves everything it printed up to that moment
// on disk. Redaction runs per chunk, which can miss a secret split across a
// chunk boundary — an accepted trade for output that survives a crash.
func (s *ArtifactStore) Sink(taskID string, attempt int, name string) (*ArtifactSink, error) {
	full, err := s.Path(taskID, attempt, strings.Split(name, "/")...)
	if err != nil {
		return nil, err
	}
	return s.sinkAt(full), nil
}

// RunSink is a sink for a run-level step that belongs to no task — worktree
// setup — at `.kalfa/runs/<run-id>/<name>`. Appends, so a setup retried on
// resume keeps the earlier failure beside the new attempt.
func (s *ArtifactStore) RunSink(name string) (*ArtifactSink, error) {
	elems := []string{s.Dir}
	for _, part := range strings.Split(name, "/") {
		elems = append(elems, Safe(part))
	}
	full := filepath.Join(elems...)
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		return nil, err
	}
	return s.sinkAt(full), nil
}

func (s *ArtifactStore) sinkAt(full string) *ArtifactSink {
	return &ArtifactSink{Path: s.Rel(full), store: s, full: full}
}

// Write appends one chunk, redacted. An empty chunk is ignored.
func (k *ArtifactSink) Write(chunk string) {
	if chunk == "" {
		return
	}
	result := k.store.redactor.Redact(chunk)
	k.redacted = k.redacted || result.Redacted
	buffer := []byte(result.Text)
	k.bytes += len(buffer)
	// Synchronous, deliberately. A buffered stream can lose its tail when the
	// process is killed, and the tail is the part an operator wants — the
	// last thing a hung builder printed before it stopped. It also means
	// anything tailing this file sees each chunk the moment Kalfa did.
	//
	// An agent running loose in the repository can delete this file mid run.
	// Losing a transcript is not a reason to lose the run, so errors are
	// ignored.
	if k.file == nil {
		f, err := os.OpenFile(k.full, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
		if err != nil {
			return
		}
		k.file = f
	}
	_, _ = k.file.Write(buffer)
}

// Close releases the file and returns the sink's reference, with its byte
// count.
func (k *ArtifactSink) Close() ArtifactRef {
	if k.file != nil {
		// Already gone or not; nothing left to release either way.
		_ = k.file.Close()
		k.file = nil
	}
	bytes := k.bytes
	return ArtifactRef{Path: k.store.Rel(k.full), Redacted: k.redacted, Bytes: &bytes}
}

// Rel returns absolute as a repo-relative path with forward slashes.
func (s *ArtifactStore) Rel(absolute string) string {
	return RepoRelative(s.cwd, absolute)
}

var (
	unsafeUnit = regexp.MustCompile(`[^A-Za-z0-9._-]`)
	dotRun     = regexp.MustCompile(`\.{2,}`)
)

// Safe keeps task ids and gate names from escaping the run directory.
//
// Both come from files a human wrote — the plan and the config — but they
// become filesystem paths here, and `..` in a task id must not be able to
// write outside `.kalfa/`.
//
// The JavaScript pattern has no `u` flag, so it replaces each UTF-16 code
// unit: a character outside the BMP becomes two underscores. An invalid
// UTF-8 byte becomes one.
func Safe(part string) string {
	out := unsafeUnit.ReplaceAllStringFunc(part, func(m string) string {
		r, _ := utf8.DecodeRuneInString(m)
		if r > 0xFFFF {
			return "__"
		}
		return "_"
	})
	out = dotRun.ReplaceAllString(out, "_")
	if out == "" {
		return "_"
	}
	return out
}
