package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestNormalizeMatchesTheGenerator checks the Go normaliser against the
// output of the JavaScript one in scripts/e2e-parity.mjs, one named case per
// rule (normalize-cases.json, normalize-expected.json).
func TestNormalizeMatchesTheGenerator(t *testing.T) {
	var cases []struct {
		Name  string `json:"name"`
		Input string `json:"input"`
		Paths Paths  `json:"paths"`
		JSON  bool   `json:"json"`
	}
	var expected []struct {
		Name   string `json:"name"`
		Output string `json:"output"`
	}
	readJSON(t, filepath.Join(e2eDir(t), "normalize-cases.json"), &cases)
	readJSON(t, filepath.Join(e2eDir(t), "normalize-expected.json"), &expected)
	if len(cases) != len(expected) {
		t.Fatalf("%d cases but %d expected outputs: the goldens are maintained by hand (testdata/parity/README.md): add the missing expected output", len(cases), len(expected))
	}
	for i, c := range cases {
		if expected[i].Name != c.Name {
			t.Fatalf("case %d is %q but the golden has %q", i, c.Name, expected[i].Name)
		}
		t.Run(c.Name, func(t *testing.T) {
			input := c.Input
			if c.JSON {
				var err error
				if input, err = CanonicalJSON(input); err != nil {
					t.Fatal(err)
				}
			}
			if got := Normalize(input, c.Paths); got != expected[i].Output {
				t.Errorf("Normalize(%q)\n got: %q\nwant: %q", c.Input, got, expected[i].Output)
			}
		})
	}
}

// TestNormalizeRules covers each rule on its own, independently of the
// generator's vectors.
func TestNormalizeRules(t *testing.T) {
	win := Paths{
		Repo: []string{`C:\Temp\kalfa-e2e-abc\repo`, `C:\Users\RUNNER~1\Temp\kalfa-e2e-abc\repo`},
		Tmp:  []string{`C:\Temp\kalfa-e2e-abc`, `C:\Temp`},
	}
	posix := Paths{Repo: []string{"/tmp/x/repo"}, Tmp: []string{"/tmp/x", "/tmp"}}
	cases := []struct {
		name, in, want string
		paths          Paths
	}{
		{"crlf", "a\r\nb\r\n", "a\nb\n", posix},
		{"repo backslash", `at C:\Temp\kalfa-e2e-abc\repo\kalfa.yaml`, "at <REPO>/kalfa.yaml", win},
		{"repo forward slash", "at C:/Temp/kalfa-e2e-abc/repo/a/b", "at <REPO>/a/b", win},
		{"repo json escaped", `"C:\\Temp\\kalfa-e2e-abc\\repo\\p.json"`, `"<REPO>/p.json"`, win},
		{"repo short form", `C:\Users\RUNNER~1\Temp\kalfa-e2e-abc\repo`, "<REPO>", win},
		{"repo lower-cased", `"c:\\temp\\kalfa-e2e-abc\\repo\\.kalfa" c:\users\runner~1\temp\kalfa-e2e-abc\repo`, `"<REPO>/.kalfa" <REPO>`, win},
		{"repo before tmp", "/tmp/x/repo/a /tmp/x/home /tmp/y", "<REPO>/a <TMP>/home <TMP>/y", posix},
		{"run id", "kalfa/20261210-123456 x", "kalfa/<RUN_ID> x", posix},
		{"time", "at 2026-12-10T01:02:03.456Z.", "at <TIME>.", posix},
		{"time with offset", "2026-12-10T01:02:03+03:00", "<TIME>", posix},
		{"duration text", "ok  12.3s  ·  0.1s", "ok  <DURATION>  ·  <DURATION>", posix},
		{"duration json", `"durationMs": 395`, `"durationMs": <DURATION>`, posix},
		{"pid json", `{"pid":4242}`, `{"pid":<PID>}`, posix},
		{"sha full", "0123456789abcdef0123456789abcdef01234567", "<SHA>", posix},
		{"sha abbreviated", "done 1a2b3c4 and abcdef123456", "done <SHA> and <SHA>", posix},
		{"sha too short or long", "abc123 abcdef1234567", "abc123 abcdef1234567", posix},
		{"everything else untouched", "$1.0250 2/2 done 12s 4.5ms", "$1.0250 2/2 done 12s 4.5ms", posix},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Normalize(c.in, c.paths); got != c.want {
				t.Errorf("Normalize(%q)\n got: %q\nwant: %q", c.in, got, c.want)
			}
		})
	}
}

func TestCanonicalJSONSortsKeysAtEveryLevel(t *testing.T) {
	in := `{"b":1,"a":{"z":[{"y":2,"x":0.1}],"10":true,"2":null},"c":"é<>"}`
	want := "{\n  \"a\": {\n    \"2\": null,\n    \"10\": true,\n    \"z\": [\n      {\n        \"x\": 0.1,\n        \"y\": 2\n      }\n    ]\n  },\n  \"b\": 1,\n  \"c\": \"é<>\"\n}"
	got, err := CanonicalJSON(in)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("CanonicalJSON\n got: %q\nwant: %q", got, want)
	}
	if !ComparedAsJSONValue(".kalfa/state.json") || ComparedAsJSONValue("kalfa.plan.json") || ComparedAsJSONValue(".kalfa/journal.jsonl") {
		t.Error("ComparedAsJSONValue picks the wrong files")
	}
}

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
