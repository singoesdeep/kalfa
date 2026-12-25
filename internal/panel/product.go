package panel

import (
	"bytes"
	"errors"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/singoesdeep/kalfa/internal/git"
	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// product.go serves the files a non-build task made (docs/BEYOND-TESTS.md B5,
// ADR 0351). A model made them, so none may ever run on the panel's origin.

// PRODUCT_LIMIT is the largest product file served; a larger one is refused.
const PRODUCT_LIMIT = 10 * 1024 * 1024

// productImages are the image types served as images, by lower-case
// extension, with the test the first bytes must pass.
var productImages = map[string]struct {
	contentType string
	matches     func([]byte) bool
}{
	".png":  {"image/png", isPNG},
	".jpg":  {"image/jpeg", isJPEG},
	".jpeg": {"image/jpeg", isJPEG},
	".gif":  {"image/gif", isGIF},
	".webp": {"image/webp", isWebP},
}

func isPNG(b []byte) bool  { return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) }
func isJPEG(b []byte) bool { return bytes.HasPrefix(b, []byte("\xff\xd8\xff")) }
func isGIF(b []byte) bool {
	return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
}
func isWebP(b []byte) bool {
	return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
}

// productText are the lower-case extensions served as plain text.
var productText = []string{".md", ".markdown", ".txt", ".csv", ".tsv", ".json", ".yaml", ".yml"}

// productType is how a product is served: its content type, and its
// Content-Disposition, which is empty for what a browser may show. Whatever is
// not in the tables above, or does not hold what its name says, is a download.
func productType(name string, data []byte) (contentType, disposition string) {
	ext := strings.ToLower(extname(path.Base(name)))
	if image, ok := productImages[ext]; ok && image.matches(data) {
		return image.contentType, ""
	}
	if slices.Contains(productText, ext) && utf8.Valid(data) && !bytes.Contains(data, []byte{0}) {
		return DefaultTextContentType, ""
	}
	disposition = mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)})
	if disposition == "" {
		disposition = "attachment"
	}
	return "application/octet-stream", disposition
}

// readProduct is one product file of one task, with the bytes the task's
// commit has. name must be, character for character, one of the products the
// run recorded for the task: nothing else is ever looked up.
func readProduct(cwd, stateDir, runID, taskID, name string) (Response, error) {
	st := runState(cwd, stateDir, runID, nil)
	if st.Value == nil {
		message := "run " + runID + " has no recorded state"
		if st.IsProblem() {
			message = "the state of run " + runID + " could not be read"
		}
		return Response{}, notFound(message)
	}
	task, ok := st.Value.Tasks.Get(taskID)
	if !ok || task == nil {
		return Response{}, notFound("no task " + jsstr.Encode(taskID) + " in run " + runID)
	}
	if !slices.Contains(task.Products, name) {
		return Response{}, notFound("no such product of task " + taskID + " in run " + runID)
	}
	if task.Commit == nil || *task.Commit == "" {
		return Response{}, notFound("task " + taskID + " of run " + runID +
			" has no commit, so the panel cannot tell which version of the file is its product")
	}
	data, err := git.FileAtCommit(cwd, *task.Commit, name, PRODUCT_LIMIT)
	var tooLarge *git.FileTooLargeError
	var gitErr *git.GitError
	switch {
	case errors.As(err, &tooLarge):
		return Response{}, &HttpError{Status: http.StatusRequestEntityTooLarge, Code: "product_too_large",
			Message: name + " is too large to show: " + tooLarge.Error() + " bytes"}
	case errors.Is(err, git.ErrNoFile):
		return Response{}, notFound("commit " + *task.Commit + " of task " + taskID + " has no file " + name)
	case errors.As(err, &gitErr):
		return Response{}, notFound("commit " + *task.Commit + " of task " + taskID + " could not be read: " + gitErr.Error())
	case err != nil:
		return Response{}, err
	}
	contentType, disposition := productType(name, data)
	return Bytes(http.StatusOK, data, contentType, disposition), nil
}
