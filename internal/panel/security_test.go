package panel

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The port of tests/panel-security.test.ts. Every case that a pure function
// decides is ported here, as a subtest named after its it(...) (an it.each
// row is a subtest of its own, its %s filled in).
//
// These cases need the running server — a real HTTP request to 127.0.0.1 —
// and are ported with it, in internal/panel/server_test.go. Where a case
// below also has an HTTP half (the status code and JSON error code the server
// answers with), that half moves there too.
//
//   - listens on 127.0.0.1 and nowhere else (the address and URL; LOOPBACK is checked here)
//   - refuses /api without a token with 401 and a JSON error
//   - refuses a wrong token, including one that is a prefix of the right one
//   - answers ping with the right token in the header
//   - does not accept ?token= on an ordinary endpoint
//   - accepts ?token= on a server-sent-event endpoint, and only the right one
//   - accepts ?token= only for the stream route the method selects, not for a POST sharing its path
//   - refuses an unknown /api path without the token with 401, not 404
//   - serves static files without a token
//   - accepts 127.0.0.1:<port> and localhost:<port> (the 200s; HostAllowed is checked here)
//   - refuses %s with 403, for the API and static files alike (the 403 and forbidden_host; HostAllowed is checked here)
//   - accepts the panel’s own origin and a request with no Origin (the 200s; OriginAllowed is checked here)
//   - refuses an Origin that is not the origin of the request’s own Host (%s) with 403 (the 403 and forbidden_origin)
//   - refuses Origin %s with 403 (the 403 and forbidden_origin)
//   - refuses a foreign-origin POST before it reaches the route (the 403 before the handler; OriginAllowed is checked here)
//   - on %s (security headers on every response)
//   - answers %s with the panel’s own status, headers and JSON error
//   - documents the panel 417 for unsupported expectations as an option under RFC 9110
//   - applies the Host and Origin checks before answering an unsupported Expect header
//   - still serves a request that sends Expect: 100-continue
//   - answers %s with 404 and nothing from outside the UI directory (the 404; ResolveInside is checked here)
//   - serves a file inside, with its content type and no caching (the headers; ResolveInside is checked here)
//   - does not serve a file whose type is not on the list
//   - serves the absolute path of a file that exists inside the UI only through the UI path (the 404)
//   - parses a JSON body and hands it to the route
//   - refuses a body over 1 MB with 413 as a JSON error
//   - accepts a body of exactly 1 MB
//   - refuses malformed JSON with 400 as a JSON error
//   - refuses a POST that is not content-type: application/json
//   - refuses a state-changing method on a GET route

const testToken = "test-token-0123456789abcdef0123456789"

// testPort stands in for the listening port of the TypeScript's server.
const testPort = 4517

func TestPanelSecurityLoopbackOnly(t *testing.T) {
	t.Run("listens on 127.0.0.1 and nowhere else", func(t *testing.T) {
		if LOOPBACK != "127.0.0.1" {
			t.Fatalf("LOOPBACK = %q", LOOPBACK)
		}
	})
}

func TestPanelSecurityToken(t *testing.T) {
	t.Run("compares tokens of any length without throwing", func(t *testing.T) {
		if !TokenMatches(testToken, testToken) {
			t.Error("the right token does not match")
		}
		if TokenMatches(testToken, "") {
			t.Error("an empty (missing) token matches")
		}
		if TokenMatches(testToken, strings.Repeat("x", 1000)) {
			t.Error("a long wrong token matches")
		}
		// The HTTP case's wrong tokens, as the comparison sees them.
		for _, wrong := range []string{"wrong", testToken[:len(testToken)-1], testToken + "x"} {
			if TokenMatches(testToken, wrong) {
				t.Errorf("TokenMatches(%q) = true", wrong)
			}
		}
	})

	t.Run("creates a fresh token of at least 128 bits each call", func(t *testing.T) {
		seen := map[string]bool{}
		for i := 0; i < 100; i++ {
			tok := CreateToken()
			// randomBytes(32).toString('base64url'): 43 characters, 256 bits.
			if len(tok) != 43 || strings.ContainsAny(tok, "+/=") {
				t.Fatalf("CreateToken() = %q", tok)
			}
			if seen[tok] {
				t.Fatalf("CreateToken() repeated %q", tok)
			}
			seen[tok] = true
		}
	})
}

func TestPanelSecurityHostCheck(t *testing.T) {
	t.Run("accepts 127.0.0.1:<port> and localhost:<port>", func(t *testing.T) {
		for _, host := range []string{
			fmt.Sprintf("127.0.0.1:%d", testPort),
			fmt.Sprintf("localhost:%d", testPort),
			fmt.Sprintf("LocalHost:%d", testPort),
		} {
			if !HostAllowed(host, testPort) {
				t.Errorf("HostAllowed(%q) = false", host)
			}
		}
	})

	refused := []struct{ label, host string }{
		{"a foreign name", fmt.Sprintf("evil.example:%d", testPort)},
		{"a rebinding name with the right port", fmt.Sprintf("attacker.test:%d", testPort)},
		{"the right name on another port", fmt.Sprintf("127.0.0.1:%d", testPort+1)},
		{"no port", "127.0.0.1"},
		{"localhost with no port", "localhost"},
		{"no Host header", ""},
	}
	for _, c := range refused {
		t.Run(fmt.Sprintf("refuses %s with 403, for the API and static files alike", c.label), func(t *testing.T) {
			if HostAllowed(c.host, testPort) {
				t.Fatalf("HostAllowed(%q) = true", c.host)
			}
		})
	}
}

func TestPanelSecurityOriginCheck(t *testing.T) {
	own := func(name string) string { return fmt.Sprintf("http://%s:%d", name, testPort) }
	host := func(name string) string { return fmt.Sprintf("%s:%d", name, testPort) }

	t.Run("accepts the panel’s own origin and a request with no Origin", func(t *testing.T) {
		if !OriginAllowed(ptr(own("127.0.0.1")), testPort, host("127.0.0.1")) {
			t.Error("127.0.0.1 origin refused")
		}
		if !OriginAllowed(ptr(own("localhost")), testPort, host("localhost")) {
			t.Error("localhost origin refused")
		}
		if !OriginAllowed(nil, testPort, host("127.0.0.1")) {
			t.Error("no Origin refused")
		}
		// Without a host, either loopback origin is the panel's own.
		if !OriginAllowed(ptr(own("localhost")), testPort, "") || !OriginAllowed(ptr(own("127.0.0.1")), testPort, "") {
			t.Error("own origin refused without a host")
		}
	})

	mismatched := []struct{ label, host, origin string }{
		{"Host 127.0.0.1, Origin localhost", host("127.0.0.1"), own("localhost")},
		{"Host localhost, Origin 127.0.0.1", host("localhost"), own("127.0.0.1")},
	}
	for _, c := range mismatched {
		t.Run(fmt.Sprintf("refuses an Origin that is not the origin of the request’s own Host (%s) with 403", c.label), func(t *testing.T) {
			if OriginAllowed(ptr(c.origin), testPort, c.host) {
				t.Fatalf("OriginAllowed(%q, host %q) = true", c.origin, c.host)
			}
		})
	}

	for _, origin := range []string{"https://evil.example", "null", "http://127.0.0.1:1"} {
		t.Run(fmt.Sprintf("refuses Origin %s with 403", origin), func(t *testing.T) {
			if OriginAllowed(ptr(origin), testPort, host("127.0.0.1")) {
				t.Fatalf("OriginAllowed(%q) = true", origin)
			}
		})
	}

	t.Run("refuses a foreign-origin POST before it reaches the route", func(t *testing.T) {
		if OriginAllowed(ptr("https://evil.example"), testPort, host("127.0.0.1")) {
			t.Fatal("foreign origin allowed")
		}
		// A present but empty Origin is not the panel's own (the TypeScript's '').
		if OriginAllowed(ptr(""), testPort, host("127.0.0.1")) {
			t.Fatal("empty Origin allowed")
		}
	})
}

func TestPanelSecurityHeaders(t *testing.T) {
	t.Run("matches the values docs/PANEL.md gives", func(t *testing.T) {
		want := map[string]string{
			"Content-Security-Policy": "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
			"X-Content-Type-Options":  "nosniff",
			"Referrer-Policy":         "no-referrer",
		}
		if len(SECURITY_HEADERS) != len(want) {
			t.Fatalf("SECURITY_HEADERS = %v", SECURITY_HEADERS)
		}
		for name, value := range want {
			if SECURITY_HEADERS[name] != value {
				t.Errorf("SECURITY_HEADERS[%q] = %q, want %q", name, SECURITY_HEADERS[name], value)
			}
		}
	})
}

// uiFixture is the TypeScript's beforeAll: a ui directory with index.html,
// css/a.css and notes.txt, and secret.json beside it, outside.
func uiFixture(t *testing.T) (base, ui string) {
	t.Helper()
	base = t.TempDir()
	ui = filepath.Join(base, "ui")
	if err := os.MkdirAll(filepath.Join(ui, "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		filepath.Join(ui, "index.html"):    "<!doctype html><title>ui</title>",
		filepath.Join(ui, "css", "a.css"):  "body{}",
		filepath.Join(ui, "notes.txt"):     "not a served type",
		filepath.Join(base, "secret.json"): `{"secret":"SECRET-OUTSIDE-UI"}`,
	} {
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return base, ui
}

// encodeURIComponent is JavaScript's, for building the request targets the
// TypeScript test builds.
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	ia, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	ib, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(ia, ib)
}

func TestPanelSecurityStaticPathTraversal(t *testing.T) {
	base, ui := uiFixture(t)

	traversals := []string{
		"/../secret.json",
		"/css/../../secret.json",
		"/%2e%2e/secret.json",
		"/%2E%2E/secret.json",
		"/css/%2e%2e/%2e%2e/secret.json",
		"/%2e%2e%2fsecret.json",
		"/..%2fsecret.json",
		"/..%5csecret.json",
		`/..\secret.json`,
		`/css\..\..\secret.json`,
		"/%5c..%5csecret.json",
		"//etc/passwd",
		"/%2fetc%2fpasswd",
		"/C:/Windows/win.ini",
		"/C:%5cWindows%5cwin.ini",
		"/" + encodeURIComponent(filepath.Join(os.TempDir(), "x")),
		"/" + encodeURIComponent(filepath.Join(base, "secret.json")),
		"/css/%00a.css",
		"/%",
		"/./index.html",
	}
	for _, path := range traversals {
		t.Run(fmt.Sprintf("answers %s with 404 and nothing from outside the UI directory", path), func(t *testing.T) {
			if got, ok := ResolveInside(ui, path); ok {
				t.Fatalf("ResolveInside(%q) = %q", path, got)
			}
		})
	}

	t.Run("serves a file inside, with its content type and no caching", func(t *testing.T) {
		got, ok := ResolveInside(ui, "/css/a.css")
		if !ok || !sameFile(t, got, filepath.Join(ui, "css", "a.css")) {
			t.Fatalf("ResolveInside(/css/a.css) = %q, %v", got, ok)
		}
		for _, index := range []string{"/", "/%69ndex.html"} {
			got, ok := ResolveInside(ui, index)
			if !ok || !sameFile(t, got, filepath.Join(ui, "index.html")) {
				t.Fatalf("ResolveInside(%q) = %q, %v", index, got, ok)
			}
		}
		// A directory, and a directory's missing index.html, are not files.
		for _, path := range []string{"/css", "/css/", "/missing.html"} {
			if got, ok := ResolveInside(ui, path); ok {
				t.Fatalf("ResolveInside(%q) = %q", path, got)
			}
		}
	})

	t.Run("serves the absolute path of a file that exists inside the UI only through the UI path", func(t *testing.T) {
		abs := "/" + strings.ReplaceAll(filepath.Join(ui, "index.html"), `\`, "/")
		if got, ok := ResolveInside(ui, abs); ok {
			t.Fatalf("ResolveInside(%q) = %q", abs, got)
		}
	})

	t.Run("refuses a link inside the UI directory that leads outside it", func(t *testing.T) {
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, "secret.json"), []byte("SECRET-OUTSIDE-UI"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(ui, "linked")
		if runtime.GOOS == "windows" {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
				t.Fatalf("mklink /J: %v %s", err, out)
			}
		} else if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if got, ok := ResolveInside(ui, "/linked/secret.json"); ok {
			t.Fatalf("ResolveInside followed a link out of the UI directory: %q", got)
		}
	})
}

func ptr(s string) *string { return &s }
