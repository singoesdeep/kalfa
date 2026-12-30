package plan

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/validation"
)

// The task kinds (docs/BEYOND-TESTS.md B1). A task without a kind is a build
// task; every other kind makes a product that is judged against criteria.
const (
	KindBuild    = "build"
	KindResearch = "research"
	KindAsset    = "asset"
	KindDesign   = "design"
	KindDocument = "document"
)

var taskKinds = []string{KindBuild, KindResearch, KindAsset, KindDesign, KindDocument}

// SnapshotRoot is where Kalfa keeps the snapshots of research sources, one
// directory per task: see SnapshotDir. No research task
// may have its output there.
const SnapshotRoot = researchDir + "sources/"

const (
	researchDir      = "docs/research/"
	assetDir         = "assets/generated/"
	defaultDimension = 1024
	maxSlugLength    = 40
)

// KindOrBuild is the task's kind, KindBuild when it has none.
func (t Task) KindOrBuild() string {
	if t.Kind == "" {
		return KindBuild
	}
	return t.Kind
}

// IsProduct is whether the task makes a product judged against criteria
// rather than code judged by gates: true for every kind except build.
func (t Task) IsProduct() bool { return t.KindOrBuild() != KindBuild }

// ProductPath is where the task's product goes: its cleaned output, or its
// kind's default. It uses forward slashes, and ends in one exactly when the
// output was written as a directory. It is "" for a task with neither.
func (t Task) ProductPath() string {
	if t.Output != "" {
		return cleanOutput(t.Output)
	}
	switch t.KindOrBuild() {
	case KindAsset:
		return assetDir + safeID(t.ID) + "/"
	case KindResearch:
		return researchDir + safeID(t.ID) + "-" + titleSlug(t.Title) + ".md"
	}
	return ""
}

// SnapshotDir is the directory, ending in a slash, for the snapshots of a
// research task's sources. It is "" for every other kind.
func (t Task) SnapshotDir() string {
	if t.KindOrBuild() != KindResearch {
		return ""
	}
	return SnapshotRoot + safeID(t.ID) + "/"
}

// underSnapshotRoot is whether a cleaned path lies under SnapshotRoot on any
// OS: in any letter case, and with the trailing dots and spaces that Windows
// drops from each segment.
func underSnapshotRoot(cleaned string) bool {
	segments := strings.Split(strings.ToLower(cleaned), "/")
	for i, segment := range segments {
		segments[i] = strings.TrimRight(segment, ". ")
	}
	return strings.HasPrefix(strings.Join(segments, "/"), SnapshotRoot)
}

// Dimensions is the task's size in pixels, 1024 by 1024 when it has none.
func (t Task) Dimensions() (width, height int) {
	if w, h, ok := parseSize(t.Size); ok {
		return w, h
	}
	return defaultDimension, defaultDimension
}

var sizePattern = regexp.MustCompile(`^([1-9][0-9]*)x([1-9][0-9]*)$`)

func parseSize(s string) (width, height int, ok bool) {
	m := sizePattern.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false
	}
	width, errW := strconv.Atoi(m[1])
	height, errH := strconv.Atoi(m[2])
	return width, height, errW == nil && errH == nil
}

// cleanOutput is path.Clean with either separator read as `/`, keeping the
// trailing one that marks a directory.
func cleanOutput(output string) string {
	slashed := strings.ReplaceAll(output, `\`, "/")
	cleaned := path.Clean(slashed)
	if strings.HasSuffix(slashed, "/") && !strings.HasSuffix(cleaned, "/") {
		cleaned += "/"
	}
	return cleaned
}

// outputProblem is why output is not a path inside the repository that a
// product may be written to, or "". The rules are the same on every OS: a
// plan written on one is run on another.
func outputProblem(output string) string {
	if strings.TrimSpace(output) == "" {
		return "must not be empty"
	}
	if !IsRepoRelativePath(output) {
		return "must be a path relative to the repository, with no drive letter and no `..`"
	}
	// A colon is a drive letter or an NTFS stream (`.git::$INDEX_ALLOCATION`
	// is .git).
	if strings.ContainsFunc(output, func(r rune) bool { return r < 0x20 || r == 0x7f || r == ':' }) {
		return "must not contain `:` or control characters"
	}
	cleaned := strings.TrimSuffix(cleanOutput(output), "/")
	if cleaned == "." {
		return "must name a file or directory, not the repository itself"
	}
	for _, segment := range strings.Split(cleaned, "/") {
		// Windows drops trailing dots and spaces, so `.git.` is .git and
		// `.. ` is `..`.
		switch strings.ToLower(strings.TrimRight(segment, ". ")) {
		case "":
			return "must not have a path segment made only of dots and spaces"
		case ".git", "git~1", ".kalfa", "kalfa~1":
			return "must not be inside .git or .kalfa"
		}
	}
	return ""
}

func isMarkdownFile(p string) bool {
	return strings.HasSuffix(p, ".md") && path.Base(p) != ".md"
}

// reservedName matches the device names Windows opens instead of a file,
// whatever extension follows.
var reservedName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)

// safeID is a task id as part of a file name that is safe on every OS. The
// id pattern still allows `..`, `.git`, a trailing dot and device names.
func safeID(id string) string {
	safe := strings.Map(func(r rune) rune {
		if isASCIIAlnum(r) || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, id)
	middle := strings.TrimLeft(safe, ".")
	leading := len(safe) - len(middle)
	trimmed := strings.TrimRight(middle, ".")
	safe = strings.Repeat("-", leading) + trimmed + strings.Repeat("-", len(middle)-len(trimmed))
	if reservedName.MatchString(safe) {
		return "_" + safe
	}
	return safe
}

// titleSlug is a title as a short lower-case ASCII slug, "research" when
// nothing of it is left.
func titleSlug(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !isASCIIAlnum(r) })
	slug := strings.Join(words, "-")
	if len(slug) > maxSlugLength {
		slug = strings.TrimRight(slug[:maxSlugLength], "-")
	}
	if slug == "" {
		return KindResearch
	}
	return slug
}

func isASCIIAlnum(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

// productFields parses the optional kind, output, criteria, size and
// headings of a task, each on its own; productRules checks them together.
func (p *parser) productFields(t *Task, obj map[string]any, path []string) validation.Status {
	status := validation.Valid
	if kind, present := obj["kind"]; present {
		if s, ok := kind.(string); ok && slices.Contains(taskKinds, s) {
			t.Kind = s
		} else {
			p.add(validation.InvalidEnum(validation.Join(path, "kind"), taskKinds, kind))
			status = validation.Aborted
		}
	}
	var st validation.Status
	if output, present := obj["output"]; present {
		t.Output, st = p.str(output, true, validation.Join(path, "output"), 0)
		status = status.Merge(st)
	}
	t.Criteria, st = p.nonBlankStrings(obj, "criteria", path)
	status = status.Merge(st)
	if size, present := obj["size"]; present {
		t.Size, st = p.str(size, true, validation.Join(path, "size"), 0)
		status = status.Merge(st)
	}
	t.Headings, st = p.nonBlankStrings(obj, "headings", path)
	return status.Merge(st)
}

// nonBlankStrings parses an optional list of non-empty strings, nil when
// absent.
func (p *parser) nonBlankStrings(obj map[string]any, key string, path []string) ([]string, validation.Status) {
	v, present := obj[key]
	if !present {
		return nil, validation.Valid
	}
	listPath := validation.Join(path, key)
	list, status := p.strArray(v, listPath)
	if status == validation.Aborted {
		return list, status
	}
	for i, s := range list {
		if strings.TrimSpace(s) == "" {
			p.add(validation.Custom(validation.Join(listPath, validation.Index(i)), "must not be empty"))
			status = status.Merge(validation.Dirty)
		}
	}
	return list, status
}

// productRules checks a task's kind against its other fields. It runs from
// task(), so a replan's payload is held to it under the payload's own paths.
// obj tells a field given as "" or [] from an absent one.
func (p *parser) productRules(t Task, obj map[string]any, path []string) validation.Status {
	status := validation.Valid
	reject := func(key, message string) {
		p.add(validation.Custom(validation.Join(path, key), message))
		status = validation.Dirty
	}
	has := func(key string) bool {
		_, present := obj[key]
		return present
	}

	if !t.IsProduct() {
		for _, key := range []string{"output", "criteria", "size", "headings"} {
			if has(key) {
				reject(key, "`"+key+"` needs a non-build `kind`")
			}
		}
		return status
	}

	kind := t.KindOrBuild()
	if t.Review != nil && !*t.Review {
		reject("review", "`review: false` is not allowed on a "+kind+" task: its review is its only check")
	}
	if has("output") {
		if problem := outputProblem(t.Output); problem != "" {
			reject("output", "`output` "+problem)
		} else if product := t.ProductPath(); kind == KindDocument && !isMarkdownFile(product) {
			reject("output", "the `output` of a document task must be a .md file")
		} else if kind == KindResearch && (!strings.HasPrefix(product, researchDir) || !isMarkdownFile(product)) {
			reject("output", "the `output` of a research task must be a .md file under "+researchDir)
		} else if kind == KindResearch && underSnapshotRoot(product) {
			reject("output", "the `output` of a research task must not be under "+SnapshotRoot+": that directory is Kalfa's own, for the snapshots of the sources")
		}
	} else if kind == KindDocument || kind == KindDesign {
		reject("output", "a "+kind+" task needs an `output`")
	}
	if len(t.Criteria) == 0 {
		reject("criteria", "a task of kind "+kind+" needs at least one criterion")
	}
	if has("size") {
		if kind != KindAsset {
			reject("size", "`size` is only for a task of kind asset")
		} else if _, _, ok := parseSize(t.Size); !ok {
			reject("size", "`size` must be WIDTHxHEIGHT with two positive integers, such as 512x512")
		}
	}
	if has("headings") && kind != KindDocument {
		reject("headings", "`headings` is only for a task of kind document")
	}
	return status
}
