package plan

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// planWith is a plan whose second task has the given extra JSON members, so
// that issue paths start at tasks.1.
func planWith(extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return `{"version":1,"goal":"g","tasks":[{"id":"T1","title":"one"},{"id":"T2","title":"Two things"` + extra + `}]}`
}

func issuePaths(t *testing.T, extra string) []string {
	t.Helper()
	_, issues := ParsePlan(decode(t, planWith(extra)))
	paths := []string{}
	for _, issue := range issues {
		paths = append(paths, strings.Join(issue.Path, "."))
	}
	return paths
}

func TestTaskKinds(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		// The issue paths below tasks.1; none means the plan is valid.
		want []string
	}{
		{"no kind", ``, nil},
		{"build", `"kind":"build"`, nil},
		{"build with gates and review off", `"kind":"build","gates":["test"],"review":false`, nil},
		{"research", `"kind":"research","criteria":["c"]`, nil},
		{"research with output", `"kind":"research","criteria":["c"],"output":"docs/research/x.md"`, nil},
		{"asset", `"kind":"asset","criteria":["c"]`, nil},
		{"asset file with size", `"kind":"asset","criteria":["c"],"output":"img/a.png","size":"512x256"`, nil},
		{"asset directory", `"kind":"asset","criteria":["c"],"output":"img/icons/"`, nil},
		{"design file", `"kind":"design","criteria":["c"],"output":"ui/page.html"`, nil},
		{"design directory", `"kind":"design","criteria":["c"],"output":"ui"`, nil},
		{"document", `"kind":"document","criteria":["c"],"output":"docs/x.md","headings":["A"]`, nil},
		{"document with gates, a dep and review on", `"kind":"document","criteria":["c"],"output":"x.md","gates":["lint"],"deps":["T1"],"review":true`, nil},

		{"unknown kind", `"kind":"video","criteria":["c"]`, []string{"kind"}},
		{"empty kind", `"kind":""`, []string{"kind"}},
		{"kind of another type", `"kind":5`, []string{"kind"}},

		{"research without criteria", `"kind":"research"`, []string{"criteria"}},
		{"asset without criteria", `"kind":"asset"`, []string{"criteria"}},
		{"design without criteria", `"kind":"design","output":"ui"`, []string{"criteria"}},
		{"document without criteria", `"kind":"document","output":"x.md"`, []string{"criteria"}},
		{"research with empty criteria", `"kind":"research","criteria":[]`, []string{"criteria"}},
		{"asset with empty criteria", `"kind":"asset","criteria":[]`, []string{"criteria"}},
		{"design with empty criteria", `"kind":"design","output":"ui","criteria":[]`, []string{"criteria"}},
		{"document with empty criteria", `"kind":"document","output":"x.md","criteria":[]`, []string{"criteria"}},
		{"an empty criterion", `"kind":"asset","criteria":["c",""]`, []string{"criteria.1"}},
		{"a blank criterion", `"kind":"asset","criteria":[" "]`, []string{"criteria.0"}},
		{"criteria of another type", `"kind":"asset","criteria":"c"`, []string{"criteria"}},

		{"build with output", `"output":"x.md"`, []string{"output"}},
		{"build with criteria", `"kind":"build","criteria":["c"]`, []string{"criteria"}},
		{"build with empty criteria", `"criteria":[]`, []string{"criteria"}},
		{"build with size", `"size":"1x1"`, []string{"size"}},
		{"build with headings", `"headings":["A"]`, []string{"headings"}},

		{"research with review off", `"kind":"research","criteria":["c"],"review":false`, []string{"review"}},
		{"asset with review off", `"kind":"asset","criteria":["c"],"review":false`, []string{"review"}},
		{"design with review off", `"kind":"design","criteria":["c"],"output":"ui","review":false`, []string{"review"}},
		{"document with review off", `"kind":"document","criteria":["c"],"output":"x.md","review":false`, []string{"review"}},

		{"design without output", `"kind":"design","criteria":["c"]`, []string{"output"}},
		{"document without output", `"kind":"document","criteria":["c"]`, []string{"output"}},
		{"document that is not markdown", `"kind":"document","criteria":["c"],"output":"docs/x.txt"`, []string{"output"}},
		{"document that is a directory", `"kind":"document","criteria":["c"],"output":"docs/x.md/"`, []string{"output"}},
		{"research outside its directory", `"kind":"research","criteria":["c"],"output":"docs/x.md"`, []string{"output"}},
		{"research that is not markdown", `"kind":"research","criteria":["c"],"output":"docs/research/x.txt"`, []string{"output"}},

		{"research among the snapshots", `"kind":"research","criteria":["c"],"output":"docs/research/sources/x.md"`, []string{"output"}},
		{"research among the snapshots, other case", `"kind":"research","criteria":["c"],"output":"docs/research/Sources/x.md"`, []string{"output"}},
		{"research among the snapshots, trailing dot", `"kind":"research","criteria":["c"],"output":"docs/research/sources./T1/x.md"`, []string{"output"}},
		{"research in a directory of its own", `"kind":"research","criteria":["c"],"output":"docs/research/sources-of-law/x.md"`, nil},
		{"research in a file named sources", `"kind":"research","criteria":["c"],"output":"docs/research/sources.md"`, nil},

		{"size on a document", `"kind":"document","criteria":["c"],"output":"x.md","size":"1x1"`, []string{"size"}},
		{"headings on an asset", `"kind":"asset","criteria":["c"],"headings":["A"]`, []string{"headings"}},
		{"an empty heading", `"kind":"document","criteria":["c"],"output":"x.md","headings":[""]`, []string{"headings.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []string{}
			for _, w := range tc.want {
				want = append(want, "tasks.1."+w)
			}
			if got := issuePaths(t, tc.extra); !slices.Equal(got, want) {
				t.Fatalf("issue paths = %v, want %v", got, want)
			}
		})
	}
}

func TestBuildTaskFieldMessageNamesKind(t *testing.T) {
	_, issues := ParsePlan(decode(t, planWith(`"output":"x.md"`)))
	if !strings.Contains(issuesText(issues), "needs a non-build `kind`") {
		t.Fatalf("issues = %v", issues)
	}
}

func TestTaskSize(t *testing.T) {
	for size, valid := range map[string]bool{
		"1x1": true, "1920x1080": true,
		"": false, "512": false, "0x10": false, "10x0": false, "-1x5": false, "1.5x2": false,
		"5X5": false, " 5x5": false, "5x5\n": false, "5x5x5": false, "99999999999999999999x1": false,
	} {
		text, _ := json.Marshal(size)
		got := issuePaths(t, `"kind":"asset","criteria":["c"],"size":`+string(text))
		if (len(got) == 0) != valid || !valid && !slices.Equal(got, []string{"tasks.1.size"}) {
			t.Errorf("size %q: issue paths = %v, valid should be %v", size, got, valid)
		}
	}
}

func TestTaskOutputStaysInsideTheRepository(t *testing.T) {
	for _, output := range []string{
		"", " ", ".", "./", "../x.md", "a/../../x.md", `a\..\..\x.md`, "a/../x.md", "..",
		"/etc/x.md", `\x.md`, "C:/x.md", `C:\x.md`, "c:x.md", `\\server\share\x.md`, "//server/share/x.md",
		".git/x.md", ".GIT/x.md", "./.git/x.md", `.git\x.md`, ".git./x.md", ".git /x.md", "git~1/x.md",
		".git::$INDEX_ALLOCATION/x.md", "sub/.git/x.md", ".kalfa/x.md", ".Kalfa/runs/x.md",
		".. /x.md", "a/.../x.md", "a\nb/x.md",
	} {
		text, _ := json.Marshal(output)
		for _, kind := range []string{KindAsset, KindDesign, KindDocument, KindResearch} {
			got := issuePaths(t, `"kind":"`+kind+`","criteria":["c"],"output":`+string(text))
			if !slices.Equal(got, []string{"tasks.1.output"}) {
				t.Errorf("%s output %q: issue paths = %v", kind, output, got)
			}
		}
	}
	for _, output := range []string{"x.md", "./docs/x.md", `docs\x.md`, "docs/..x.md", ".github/x.md", ".gitignore.md", "a b/x.md"} {
		text, _ := json.Marshal(output)
		if got := issuePaths(t, `"kind":"document","criteria":["c"],"output":`+string(text)); len(got) != 0 {
			t.Errorf("output %q: issue paths = %v, want none", output, got)
		}
	}
}

func TestKindHelpers(t *testing.T) {
	for kind, product := range map[string]bool{
		"": false, KindBuild: false, KindResearch: true, KindAsset: true, KindDesign: true, KindDocument: true,
	} {
		task := Task{Kind: kind}
		want := kind
		if kind == "" {
			want = "build"
		}
		if task.KindOrBuild() != want || task.IsProduct() != product {
			t.Errorf("kind %q: KindOrBuild = %q, IsProduct = %v", kind, task.KindOrBuild(), task.IsProduct())
		}
	}
	if w, h := (Task{Kind: KindAsset}).Dimensions(); w != 1024 || h != 1024 {
		t.Errorf("default Dimensions = %d, %d", w, h)
	}
	if w, h := (Task{Kind: KindAsset, Size: "640x480"}).Dimensions(); w != 640 || h != 480 {
		t.Errorf("Dimensions = %d, %d", w, h)
	}
}

func TestProductPath(t *testing.T) {
	for _, tc := range []struct {
		task Task
		want string
	}{
		{Task{ID: "T1", Title: "x"}, ""},
		{Task{ID: "T1", Kind: KindDesign}, ""},
		{Task{ID: "T1", Kind: KindDocument}, ""},
		{Task{ID: "T1", Kind: KindDocument, Output: `./docs\a//x.md`}, "docs/a/x.md"},
		{Task{ID: "T1", Kind: KindAsset, Output: "img/icons/"}, "img/icons/"},
		{Task{ID: "T1", Kind: KindAsset, Output: "img/icons"}, "img/icons"},

		{Task{ID: "T1", Kind: KindAsset}, "assets/generated/T1/"},
		{Task{ID: "a:b?c", Kind: KindAsset}, "assets/generated/a-b-c/"},
		{Task{ID: "..", Kind: KindAsset}, "assets/generated/--/"},
		{Task{ID: ".git", Kind: KindAsset}, "assets/generated/-git/"},
		{Task{ID: "T1.", Kind: KindAsset}, "assets/generated/T1-/"},
		{Task{ID: "NUL", Kind: KindAsset}, "assets/generated/_NUL/"},
		{Task{ID: "com1.x", Kind: KindAsset}, "assets/generated/_com1.x/"},
		{Task{ID: "console", Kind: KindAsset}, "assets/generated/console/"},

		{Task{ID: "T3", Title: "Which HTTP library?  (Go, 2026)", Kind: KindResearch}, "docs/research/T3-which-http-library-go-2026.md"},
		{Task{ID: "T3", Title: "研究", Kind: KindResearch}, "docs/research/T3-research.md"},
		{Task{ID: "T3", Title: strings.Repeat("a", 39) + " bcd", Kind: KindResearch}, "docs/research/T3-" + strings.Repeat("a", 39) + ".md"},
	} {
		got := tc.task.ProductPath()
		if got != tc.want {
			t.Errorf("ProductPath(%+v) = %q, want %q", tc.task, got, tc.want)
		}
		if got != "" && outputProblem(got) != "" {
			t.Errorf("ProductPath %q is not a valid output: %s", got, outputProblem(got))
		}
	}
}

func TestSnapshotDir(t *testing.T) {
	for _, tc := range []struct {
		task Task
		want string
	}{
		{Task{ID: "T3", Kind: KindResearch}, "docs/research/sources/T3/"},
		{Task{ID: "T3", Kind: KindResearch, Output: "docs/research/x.md"}, "docs/research/sources/T3/"},
		{Task{ID: "..", Kind: KindResearch}, "docs/research/sources/--/"},
		{Task{ID: "T3"}, ""},
		{Task{ID: "T3", Kind: KindBuild}, ""},
		{Task{ID: "T3", Kind: KindDocument, Output: "x.md"}, ""},
		{Task{ID: "T3", Kind: KindAsset}, ""},
		{Task{ID: "T3", Kind: KindDesign, Output: "ui"}, ""},
	} {
		if got := tc.task.SnapshotDir(); got != tc.want {
			t.Errorf("SnapshotDir(%+v) = %q, want %q", tc.task, got, tc.want)
		}
	}
}

func TestSnapshotOutputMessage(t *testing.T) {
	_, issues := ParsePlan(decode(t, planWith(`"kind":"research","criteria":["c"],"output":"docs/research/Sources/x.md"`)))
	if !strings.Contains(issuesText(issues), "Kalfa's own") {
		t.Fatalf("issues = %v", issues)
	}
}

func TestProductFieldsMarshal(t *testing.T) {
	const base = `"details":"","deps":[],"files":[],"acceptance":[]`
	for _, tail := range []string{
		``,
		`,"kind":"build"`,
		`,"kind":"asset","output":"./img/","criteria":["c"],"size":"5x6"`,
		`,"gates":[],"review":true,"kind":"document","output":"x.md","criteria":["c"],"headings":[]`,
		`,"kind":"document","output":"x.md","criteria":["c","d"],"headings":["A"]`,
	} {
		text := `{"version":1,"goal":"g","tasks":[{"id":"a","title":"a",` + base + tail + `}]}`
		b, err := json.Marshal(mustParse(t, text))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != text {
			t.Errorf("\n got: %s\nwant: %s", b, text)
		}
	}
}
