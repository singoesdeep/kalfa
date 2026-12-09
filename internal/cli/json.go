package cli

import (
	"encoding/json"

	"github.com/singoesdeep/kalfa/internal/jsstr"
)

// stringifyIndent is `${JSON.stringify(v, null, 2)}\n`. json.Marshal's
// escapes (<, >, &, U+2028) are undone by jsstr, which writes strings as
// JSON.stringify does.
func stringifyIndent(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	text, err := jsstr.StringifyIndent(raw, "  ")
	if err != nil {
		return "", err
	}
	return text + "\n", nil
}
