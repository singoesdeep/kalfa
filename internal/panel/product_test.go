package panel

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const productPNG = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\xff\xfe\r\n\x00 \n"

// productRepo is a repository whose current run made the given files in task
// T2 and committed them, and whose T1 made assets/other.png.
func productRepo(t *testing.T, files map[string]string) (cwd string, names []string) {
	t.Helper()
	cwd = gitRepo(t, true)
	g := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = cwd
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("config", "core.autocrlf", "false")
	put(t, cwd, "assets/other.png", productPNG)
	put(t, cwd, "assets/unlisted.png", productPNG)
	products := []any{}
	for name, content := range files {
		put(t, cwd, name, content)
		names = append(names, name)
		products = append(products, name)
	}
	g("add", "--all")
	g("commit", "-q", "-m", "products")
	sha := g("rev-parse", "HEAD")

	task := func(id string, products []any, extra ...any) any {
		return ev(append([]any{"id", id, "status", "done", "attempts", []any{}, "kind", "asset",
			"checked", "reviewed, not tested", "products", products, "costUsd", 0, "durationMs", 1}, extra...)...)
	}
	put(t, cwd, ".kalfa/state.json", jsonLine(t, ev(
		"schemaVersion", 2, "runId", repoRunID, "startedAt", "2026-12-01T12:28:08.421Z", "planPath", "kalfa.plan.json",
		"tasks", ev(
			"T1", task("T1", []any{"assets/other.png"}, "commit", sha),
			"T2", task("T2", products, "commit", sha),
			"T3", task("T3", []any{"assets/other.png"}),
			"T4", task("T4", []any{"assets/other.png"}, "commit", strings.Repeat("0123456789", 4)),
			"T5", task("T5", []any{"assets/gone.png"}, "commit", sha),
		))))
	if err := os.MkdirAll(filepath.Join(cwd, ".kalfa", "runs", repoRunID), 0o755); err != nil {
		t.Fatal(err)
	}
	return cwd, names
}

func productURL(run, task, path string) string {
	return "/api/runs/" + run + "/product?task=" + url.QueryEscape(task) + "&path=" + url.QueryEscape(path)
}

func TestProductRouteServesTheCommittedBytes(t *testing.T) {
	files := map[string]string{
		"assets/icon.PNG":  productPNG,
		"assets/a.jpg":     "\xff\xd8\xff\xe0 jpeg",
		"assets/a.jpeg":    "\xff\xd8\xff\xe1 jpeg",
		"assets/a.gif":     "GIF89a gif",
		"assets/a.webp":    "RIFF\x04\x00\x00\x00WEBPVP8 ",
		"docs/ü & más.md":  "# Ünï\r\n<script>alert(1)</script>\n",
		"docs/plain.txt":   " text\n",
		"docs/binary.txt":  "a\x00b",
		"docs/latin.md":    "caf\xe9",
		"assets/logo.svg":  "<svg xmlns='http://www.w3.org/2000/svg' onload='alert(1)'/>",
		"assets/page.html": "<script>alert(1)</script>",
		"assets/run.js":    "alert(1)",
		"assets/fake.png":  "<html><script>alert(1)</script>",
		"assets/jpeg.png":  "\xff\xd8\xff\xe0 jpeg",
		"assets/none":      "no extension",
		"assets/empty.gif": "",
	}
	served := map[string]string{
		"assets/icon.PNG": "image/png", "assets/a.jpg": "image/jpeg", "assets/a.jpeg": "image/jpeg",
		"assets/a.gif": "image/gif", "assets/a.webp": "image/webp",
		"docs/ü & más.md": "text/plain; charset=utf-8", "docs/plain.txt": "text/plain; charset=utf-8",
	}
	cwd, names := productRepo(t, files)
	p := startPanel(t, cwd, DataDeps{})
	check := func(t *testing.T) {
		for _, name := range names {
			res := raw(t, p.port, productURL(repoRunID, "T2", name), rawOpts{headers: hdr("x-kalfa-token", p.server.Token())})
			if res.status != 200 || res.body != files[name] {
				t.Errorf("%s: %d %q", name, res.status, res.body)
			}
			if got := res.header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("%s: X-Content-Type-Options %q", name, got)
			}
			contentType, disposition := res.header.Get("Content-Type"), res.header.Get("Content-Disposition")
			if want, ok := served[name]; ok {
				if contentType != want || disposition != "" {
					t.Errorf("%s: %q, disposition %q; want %q", name, contentType, disposition, want)
				}
			} else if contentType != "application/octet-stream" || !strings.HasPrefix(disposition, "attachment; filename=") {
				t.Errorf("%s: %q, disposition %q; want a download", name, contentType, disposition)
			}
		}
	}
	t.Run("as committed", check)

	put(t, cwd, "assets/icon.PNG", "changed since")
	if err := os.RemoveAll(filepath.Join(cwd, "docs")); err != nil {
		t.Fatal(err)
	}
	t.Run("after the checkout changed", check)
}

func TestProductRouteIsAnAllowlist(t *testing.T) {
	cwd, _ := productRepo(t, map[string]string{"assets/icon.png": productPNG})
	p := startPanel(t, cwd, DataDeps{})
	if res := p.get(productURL(repoRunID, "T2", "assets/icon.png")); res.status != 200 {
		t.Fatalf("the product itself: %d %s", res.status, res.text)
	}
	for _, c := range []struct{ label, target, message string }{
		{"a committed file that is no product", productURL(repoRunID, "T2", "assets/unlisted.png"), "no such product"},
		{"../", productURL(repoRunID, "T2", "../assets/icon.png"), "no such product"},
		{"../ inside", productURL(repoRunID, "T2", "assets/../assets/icon.png"), "no such product"},
		{"./", productURL(repoRunID, "T2", "./assets/icon.png"), "no such product"},
		{"backslashes", productURL(repoRunID, "T2", `assets\icon.png`), "no such product"},
		{"another case", productURL(repoRunID, "T2", "assets/ICON.png"), "no such product"},
		{"an absolute path", productURL(repoRunID, "T2", filepath.Join(cwd, "assets", "icon.png")), "no such product"},
		{"a rooted path", productURL(repoRunID, "T2", "/assets/icon.png"), "no such product"},
		{"the directory", productURL(repoRunID, "T2", "assets"), "no such product"},
		{"another task's product", productURL(repoRunID, "T2", "assets/other.png"), "no such product"},
		{"no path", "/api/runs/" + repoRunID + "/product?task=T2", "no such product"},
		{"an unknown task", productURL(repoRunID, "T9", "assets/icon.png"), "no task"},
		{"no task", "/api/runs/" + repoRunID + "/product?path=assets/icon.png", "no task"},
		{"an unknown run", productURL("20200101-000000", "T2", "assets/icon.png"), "no run directory"},
		{"a run that climbs", productURL("..%2Fruns%2F"+repoRunID, "T2", "assets/icon.png"), "no run directory"},
		{"a task with no commit", productURL(repoRunID, "T3", "assets/other.png"), "has no commit"},
		{"a commit that is gone", productURL(repoRunID, "T4", "assets/other.png"), "could not be read"},
		{"a file the commit lacks", productURL(repoRunID, "T5", "assets/gone.png"), "has no file"},
	} {
		t.Run(c.label, func(t *testing.T) {
			res := p.get(c.target)
			message, _ := at(res.body, "error", "message").(string)
			if res.status != 404 || !strings.Contains(message, c.message) {
				t.Fatalf("%d %s, want 404 with %q", res.status, res.text, c.message)
			}
		})
	}
}

func TestProductRouteRefusesALargeFile(t *testing.T) {
	cwd, _ := productRepo(t, map[string]string{
		"assets/fits.png": productPNG + strings.Repeat("\x00", PRODUCT_LIMIT-len(productPNG)),
		"assets/big.png":  productPNG + strings.Repeat("\x00", PRODUCT_LIMIT-len(productPNG)+1),
	})
	p := startPanel(t, cwd, DataDeps{})
	if res := p.get(productURL(repoRunID, "T2", "assets/fits.png")); res.status != 200 || len(res.text) != PRODUCT_LIMIT {
		t.Fatalf("at the limit: %d, %d bytes", res.status, len(res.text))
	}
	res := p.get(productURL(repoRunID, "T2", "assets/big.png"))
	message, _ := at(res.body, "error", "message").(string)
	if res.status != 413 || at(res.body, "error", "code") != "product_too_large" ||
		!strings.Contains(message, "assets/big.png is too large to show") || !strings.Contains(message, "10485760") {
		t.Fatalf("over the limit: %d %.300s", res.status, res.text)
	}
}

func TestProductRouteHasTheRunRoutesAccessRules(t *testing.T) {
	cwd, _ := productRepo(t, map[string]string{"assets/icon.png": productPNG})
	p := startPanel(t, cwd, DataDeps{})
	token := p.server.Token()
	product := productURL(repoRunID, "T2", "assets/icon.png")
	for _, c := range []struct {
		label   string
		query   string
		headers map[string]string
		status  int
	}{
		{"no token", "", nil, 401},
		{"a wrong token", "", hdr("x-kalfa-token", "wrong"), 401},
		{"the token in the query", "&token=" + token, nil, 401},
		{"a foreign host", "", hdr("x-kalfa-token", token, "host", "evil.example"), 403},
		{"a foreign origin", "", hdr("x-kalfa-token", token, "origin", "https://evil.example"), 403},
	} {
		t.Run(c.label, func(t *testing.T) {
			for _, target := range []string{"/api/runs/" + repoRunID + "?" + c.query, product + c.query} {
				res := raw(t, p.port, target, rawOpts{headers: c.headers})
				if res.status != c.status || strings.Contains(res.body, "PNG") {
					t.Errorf("%s: %d %q, want %d", target, res.status, res.body, c.status)
				}
			}
		})
	}
}

// The page's own tests script these fields by hand; this is the server's side.
func TestOverviewCarriesWhatTheRunViewShowsOfAProduct(t *testing.T) {
	cwd := gitRepo(t, true)
	put(t, cwd, "kalfa.plan.json", `{"version":1,"goal":"g","tasks":[
		{"id":"T1","title":"Code"},
		{"id":"T2","title":"Icon","kind":"asset","output":"assets/icon.png","criteria":["is round"]}]}`)
	put(t, cwd, ".kalfa/state.json", `{"schemaVersion":2,"runId":"`+repoRunID+`","startedAt":"2026-12-01T12:28:08.421Z",
		"planPath":"kalfa.plan.json","tasks":{"T2":{"id":"T2","status":"done","kind":"asset","checked":"reviewed, not tested",
		"criteria":[{"criterion":"is round","verdict":"met","saw":"a circle","files":["assets/icon.png"]}],
		"products":["assets/icon.png"],"costUsd":0,"durationMs":1,"attempts":[{"attempt":1,"outcome":"passed","durationMs":1,
		"gates":[],"reviewFindings":0,"blockingFindings":0,"agentCostUsd":0,"reviewCostUsd":0,"startedAt":"2026-12-01T12:28:08.421Z",
		"producer":"codex:gpt-5"}]}}}`)
	res := startPanel(t, cwd, DataDeps{}).get("/api/overview")
	task := at(res.body, "plan", "tasks", 1)
	for _, c := range []struct {
		want string
		path []any
	}{
		{"asset", []any{"kind"}},
		{"is round", []any{"criteria", 0}},
		{"asset", []any{"record", "kind"}},
		{"reviewed, not tested", []any{"record", "checked"}},
		{"is round", []any{"record", "criteria", 0, "criterion"}},
		{"met", []any{"record", "criteria", 0, "verdict"}},
		{"a circle", []any{"record", "criteria", 0, "saw"}},
		{"assets/icon.png", []any{"record", "products", 0}},
		{"codex:gpt-5", []any{"record", "attempts", 0, "producer"}},
	} {
		if got := at(task, c.path...); got != c.want {
			t.Errorf("%v = %v, want %q", c.path, got, c.want)
		}
	}
	if build, _ := at(res.body, "plan", "tasks", 0).(map[string]any); build == nil || build["kind"] != nil || build["criteria"] != nil {
		t.Errorf("build task = %v", build)
	}
	if t.Failed() {
		t.Log(res.text)
	}
}
