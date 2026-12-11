package plan

import (
	"encoding/json"
	"errors"
	"strconv"

	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// plainValue converts a value in jsstr.Parse's form to the plain form the
// validation helpers understand: every *jsstr.Object becomes a
// map[string]any (recursively), so validation.Kind names it "object".
// Other values are returned unchanged.
func plainValue(v any) any {
	switch x := v.(type) {
	case *jsstr.Object:
		out := make(map[string]any, x.Len())
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			out[k] = plainValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, el := range x {
			out[i] = plainValue(el)
		}
		return out
	}
	return v
}

// numberOf is validation.Number, except that a json.Number past float64's
// range is ±Inf, as JSON.parse reads 1e309, rather than not a number.
func numberOf(v any) (float64, bool) {
	if n, ok := v.(json.Number); ok {
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return 0, false
		}
		return f, true
	}
	return validation.Number(v)
}

// jsonSyntaxError returns the error encoding/json reports for text, or nil
// when text is one complete JSON value. It is the whole-document check
// JSON.parse makes (a json.Decoder alone would accept trailing data), and its
// message is the one internal/config's readJSONFile reports.
func jsonSyntaxError(text []byte) error {
	var raw json.RawMessage
	return json.Unmarshal(text, &raw)
}
