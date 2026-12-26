package prompts

import (
	"path"
	"path/filepath"
	"strings"
)

// MaxAttachedImages is how many images are attached to a prompt for codex.
// The review prompt tells the reviewer so; the cap itself is applied where
// internal/agents builds the arguments.
const MaxAttachedImages = 10

// Screenshot is an image a gate left for the reviewer to look at.
type Screenshot struct {
	// Gate is the name of the gate that made it.
	Gate string
	// Page is what the file name says it shows: `review.png` is `review`.
	Page string
	// Path is the path the reviewer opens, with forward slashes.
	Path string
}

// NewScreenshot is the screenshot at file, made by gate.
func NewScreenshot(gate, file string) Screenshot {
	file = filepath.ToSlash(filepath.Clean(file))
	base := path.Base(file)
	return Screenshot{Gate: gate, Page: strings.TrimSuffix(base, path.Ext(base)), Path: file}
}

// reviewedFileList is fileList with the gate and page of each file that is a
// screenshot. found is whether one was.
func reviewedFileList(files []string, screenshots []Screenshot) (list string, found bool) {
	byPath := make(map[string]Screenshot, len(screenshots))
	for _, s := range screenshots {
		byPath[s.Path] = s
	}
	lines := make([]string, len(files))
	for i, file := range files {
		lines[i] = fileList([]string{file})
		if s, ok := byPath[file]; ok && IsImagePath(file) {
			found = true
			lines[i] = strings.TrimSuffix(lines[i], ")") + `; screenshot of page "` + s.Page + `", from gate "` + s.Gate + `")`
		}
	}
	if len(lines) == 0 {
		return fileList(nil), false
	}
	return strings.Join(lines, "\n"), found
}
