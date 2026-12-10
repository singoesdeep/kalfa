package panel

import (
	"errors"
	"reflect"
	"testing"
)

func TestMatchPath(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		path    string
		want    map[string]string
		ok      bool
	}{
		{"a param", "/api/runs/:runId/artifact", "/api/runs/r1/artifact", map[string]string{"runId": "r1"}, true},
		{"no params", "/api/ping", "/api/ping", map[string]string{}, true},
		{"two params", "/api/runs/:runId/tasks/:taskId", "/api/runs/r1/tasks/T2", map[string]string{"runId": "r1", "taskId": "T2"}, true},
		{"a percent-decoded param", "/api/runs/:runId", "/api/runs/a%20b%2Fc", map[string]string{"runId": "a b/c"}, true},
		{"a multi-byte param", "/api/runs/:runId", "/api/runs/%F0%9F%98%80", map[string]string{"runId": "😀"}, true},
		{"plus is not a space", "/api/runs/:runId", "/api/runs/a+b", map[string]string{"runId": "a+b"}, true},
		{"an empty param segment", "/api/runs/:runId/artifact", "/api/runs//artifact", nil, false},
		{"a longer path", "/api/runs/:runId", "/api/runs/r1/artifact", nil, false},
		{"a shorter path", "/api/runs/:runId/artifact", "/api/runs/r1", nil, false},
		{"a trailing slash", "/api/ping", "/api/ping/", nil, false},
		{"a different literal", "/api/runs/:runId/artifact", "/api/runs/r1/journal", nil, false},
		{"an undecodable %E0 param", "/api/runs/:runId", "/api/runs/%E0", nil, false},
		{"a lone percent", "/api/runs/:runId", "/api/runs/%", nil, false},
		{"a bad escape", "/api/runs/:runId", "/api/runs/%zz", nil, false},
		{"an encoded surrogate", "/api/runs/:runId", "/api/runs/%ED%A0%80", nil, false},
		{"a literal is not decoded", "/api/ping", "/api/p%69ng", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := MatchPath(c.pattern, c.path)
			if ok != c.ok {
				t.Fatalf("MatchPath(%q, %q) ok = %v, want %v", c.pattern, c.path, ok, c.ok)
			}
			if ok && !reflect.DeepEqual(got, c.want) {
				t.Fatalf("MatchPath(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
			}
		})
	}
}

func TestResponses(t *testing.T) {
	if r := Text(200, "x", ""); r.Kind != KindText || r.ContentType != "text/plain; charset=utf-8" {
		t.Fatalf("Text default content type: %+v", r)
	}
	if r := Text(201, "x", "text/html"); r.ContentType != "text/html" || r.Status != 201 {
		t.Fatalf("Text content type: %+v", r)
	}
	if r := JSON(404, map[string]any{"a": 1}); r.Kind != KindJSON || r.Status != 404 {
		t.Fatalf("JSON: %+v", r)
	}
	if r := SSE(func(*SSEStream) error { return nil }); r.Kind != KindSSE || r.Start == nil {
		t.Fatalf("SSE: %+v", r)
	}
}

func TestHttpError(t *testing.T) {
	var err error = &HttpError{Status: 404, Code: "not_found", Message: "no such run"}
	var he *HttpError
	if !errors.As(err, &he) || he.Status != 404 || he.Code != "not_found" || err.Error() != "no such run" {
		t.Fatalf("HttpError: %v", err)
	}
}

func TestDefaultCLI(t *testing.T) {
	cli, err := DefaultCLI()
	if err != nil {
		t.Fatal(err)
	}
	if cli.Path == "" || len(cli.Args) != 0 {
		t.Fatalf("DefaultCLI() = %+v", cli)
	}
}
