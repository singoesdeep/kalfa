package research

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serve(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

// respond is a handler that sends one body with one Content-Type.
func respond(contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		io.WriteString(w, body)
	}
}

func options() FetchOptions {
	return FetchOptions{
		MaxTotalBytes: 100 << 20,
		UserAgent:     "kalfa/test (+research)",
		Now:           func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 6, time.FixedZone("", 3600)) },
	}
}

func fetchAll(opts FetchOptions, urls ...string) []Fetched {
	var sources []Source
	for i, u := range urls {
		sources = append(sources, Source{N: i + 1, URL: u})
	}
	return Fetch(context.Background(), sources, opts)
}

// wantProblem checks that a source failed for the reason and left no file.
func wantProblem(t *testing.T, got Fetched, want string) {
	t.Helper()
	if s := got.Snapshot; !strings.Contains(s.Problem, want) || strings.Contains(s.Problem, "\n") || s.Text != "" || s.Binary || len(got.Files) > 0 {
		t.Errorf("snapshot %+v with %d files, want the problem %q", s, len(got.Files), want)
	}
}

func TestFetchHTML(t *testing.T) {
	var agent, cookie string
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		agent, cookie = r.UserAgent(), r.Header.Get("Cookie")
		http.SetCookie(w, &http.Cookie{Name: "a", Value: "b"})
		respond("Text/HTML; charset=UTF-8", "<head><title>The\n---\npage</title><style>x</style></head><p>a &amp; b</p><script>x</script>")(w, r)
	})
	all := fetchAll(options(), base+"/a#b", base)
	got := all[0]
	if s := got.Snapshot; s != (Snapshot{N: 1, URL: base + "/a#b", Text: "a & b", ContentType: "text/html"}) {
		t.Errorf("%+v", s)
	}
	want := "Source: " + base + "/a#b\nFinal URL: " + base + "/a#b\nTitle: The --- page\nContent-Type: text/html\nFetched: 2026-01-02T02:04:05Z\n---\na & b"
	if len(got.Files) != 1 || got.Files[0].Name != "1.txt" || string(got.Files[0].Content) != want {
		t.Errorf("files %q", got.Files)
	}
	if !strings.HasPrefix(string(got.Body), "<head>") {
		t.Errorf("body %q", got.Body)
	}
	if agent != "kalfa/test (+research)" || cookie != "" {
		t.Errorf("User-Agent %q, Cookie %q", agent, cookie)
	}
	if all[1].Snapshot.N != 2 || all[1].Files[0].Name != "2.txt" {
		t.Errorf("%+v", all[1])
	}
}

func TestFetchTypes(t *testing.T) {
	for _, c := range []struct{ contentType, body, kind, text, file string }{
		{"text/html", "<meta charset=windows-1252><p>\x93quoted\x94", "text/html", "“quoted”", ""},
		{"text/html; charset=iso-8859-1", "<meta charset=utf-8>\x92", "text/html", "’", ""},
		{"application/xhtml+xml", "<script src='a'/><p>a</p>", "application/xhtml+xml", "a", ""},
		{"text/plain; charset=windows-1252", "\x93a\x94 <b>", "text/plain", "“a” <b>", ""},
		{"application/vnd.api+json", `{"a": 1}`, "application/vnd.api+json", `{"a": 1}`, ""},
		{"image/svg+xml", "<svg/>", "image/svg+xml", "<svg/>", ""},
		{"application/yaml", "a: 1\n", "application/yaml", "a: 1\n", ""},
		{"application/octet-stream", "<html><meta charset=latin1>\x92", "text/html", "’", ""},
		{"", "plain words", "text/plain", "plain words", ""},
		{"application/octet-stream", "\x00\x01\x02", "application/octet-stream", "", "1.bin"},
		{"application/pdf", "%PDF-1.7\x00\xff\r\n", "application/pdf", "", "1.pdf"},
		{"image/png; a=b", "x", "image/png", "", "1.bin"},
	} {
		base := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header()["Content-Type"] = nil // no sniffing by the server
			if c.contentType != "" {
				w.Header().Set("Content-Type", c.contentType)
			}
			io.WriteString(w, c.body)
		})
		got := fetchAll(options(), base)[0]
		if s := got.Snapshot; s != (Snapshot{N: 1, URL: base, Text: c.text, Binary: c.file != "", ContentType: c.kind}) {
			t.Errorf("%s: %+v", c.contentType, s)
			continue
		}
		_, text, _ := strings.Cut(string(got.Files[0].Content), "\n---\n")
		if c.file == "" {
			if len(got.Files) != 1 || text != c.text {
				t.Errorf("%s: %q", c.contentType, got.Files)
			}
			continue
		}
		if len(got.Files) != 2 || got.Files[1].Name != c.file || string(got.Files[1].Content) != c.body ||
			!strings.Contains(text, c.file) || !strings.Contains(text, c.kind) {
			t.Errorf("%s: %q", c.contentType, got.Files)
		}
	}
}

func TestFetchRedirects(t *testing.T) {
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var left int
		fmt.Sscanf(r.URL.Path, "/%d", &left)
		if left > 0 {
			http.Redirect(w, r, fmt.Sprintf("/%d", left-1), http.StatusFound)
			return
		}
		respond("text/plain", r.UserAgent())(w, r)
	})
	got := fetchAll(options(), base+"/5", base+"/6")
	if s := got[0].Snapshot; s.Problem != "" || s.Text != "kalfa/test (+research)" || s.URL != base+"/5" {
		t.Errorf("5 redirects: %+v", s)
	} else if header := string(got[0].Files[0].Content); !strings.HasPrefix(header, "Source: "+base+"/5\nFinal URL: "+base+"/0\n") {
		t.Errorf("5 redirects: %s", header)
	}
	wantProblem(t, got[1], "more than 5 redirects")
}

// TestFetchChecksEveryHost names its servers, which needs a transport that
// connects every name to 127.0.0.1.
func TestFetchChecksEveryHost(t *testing.T) {
	var asked atomic.Int32
	secret := func(w http.ResponseWriter, _ *http.Request) { asked.Add(1) }
	target := ""
	mux := http.NewServeMux()
	mux.HandleFunc("docs.example.com/", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target, http.StatusFound) })
	mux.HandleFunc("ok.example.com/", respond("text/plain", "fine"))
	mux.HandleFunc("/", secret)
	addr := strings.TrimPrefix(serve(t, mux.ServeHTTP), "http://")
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, addr)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	fetch := func(rules HostRules, url string) Fetched {
		opts := options()
		opts.Rules = rules
		return fetchThrough(context.Background(), transport, []Source{{N: 1, URL: url}}, opts)[0]
	}
	rules := HostRules{Allow: []string{"*.example.com"}, Deny: []string{"evil.example.com"}}

	target = "http://ok.example.com/"
	if got := fetch(rules, "http://docs.example.com:8080/"); got.Snapshot.Text != "fine" {
		t.Errorf("%+v", got.Snapshot)
	}
	for to, want := range map[string]string{
		"http://evil.example.com/":       "host `evil.example.com` is denied by policy.web_deny",
		"http://EVIL.example.com.:81/":   "host `evil.example.com` is denied by policy.web_deny",
		"http://ｅvil.example.com/":       "host `evil.example.com` is denied by policy.web_deny",
		"http://example.com/":            "host `example.com` is not in policy.web_allow",
		"http://bücher.test/":            "host `xn--bcher-kva.test` is not in policy.web_allow",
		"ftp://ok.example.com/":          "only http and https",
		"file:///etc/passwd":             "only http and https",
		"http://user:pw@ok.example.com/": "user name or password",
	} {
		wantProblem(t, fetch(rules, to), want)
		target = to
		wantProblem(t, fetch(rules, "http://docs.example.com/"), want)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("%d requests reached a refused host", n)
	}
}

func TestFetchRefusesWithoutARequest(t *testing.T) {
	var asked atomic.Int32
	base := serve(t, func(http.ResponseWriter, *http.Request) { asked.Add(1) })
	host := strings.TrimPrefix(base, "http://")
	opts := options()
	got := fetchAll(opts, "ftp://"+host, "http://user@"+host, "http://%zz", "http:///a")
	wantProblem(t, got[0], "only http and https are fetched, not `ftp`")
	wantProblem(t, got[1], "user name or password")
	wantProblem(t, got[2], "the URL is not valid")
	wantProblem(t, got[3], "the URL has no host")
	opts.Rules.Deny = []string{"127.0.0.1"}
	wantProblem(t, fetchAll(opts, base)[0], "host `127.0.0.1` is denied by policy.web_deny")
	if n := asked.Load(); n != 0 {
		t.Errorf("%d requests", n)
	}
}

func TestFetchSize(t *testing.T) {
	body := strings.Repeat("a", maxPageBytes)
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		send := body
		if strings.Contains(r.URL.Path, "more") {
			send += "a"
		}
		if !strings.Contains(r.URL.Path, "gzip") {
			io.WriteString(w, send)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		io.WriteString(z, send)
		z.Close()
	})
	got := fetchAll(options(), base, base+"/more", base+"/gzip", base+"/gzip-more")
	for _, i := range []int{0, 2} {
		if s := got[i].Snapshot; s.Problem != "" || s.Text != body {
			t.Errorf("exactly 5 MB: %d bytes, %q", len(s.Text), s.Problem)
		}
	}
	for _, i := range []int{1, 3} {
		wantProblem(t, got[i], "larger than 5 MB")
	}
}

func TestFetchFailures(t *testing.T) {
	stop := make(chan struct{})
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/404":
			http.NotFound(w, r)
		case "/304":
			w.WriteHeader(http.StatusNotModified)
		case "/br":
			w.Header().Set("Content-Encoding", "br")
			respond("text/html", "\x0b\x02")(w, r)
		case "/cut":
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "a")
		case "/slow-body":
			io.WriteString(w, "a")
			w.(http.Flusher).Flush()
			<-stop
		case "/silent":
			<-stop
		}
	})
	// Runs before the server is closed, which waits for its handlers.
	t.Cleanup(func() { close(stop) })
	closed := httptest.NewServer(nil)
	closed.Close()

	got := fetchAll(options(), base+"/404", base+"/304", base+"/br", base+"/cut", closed.URL)
	for i, want := range []string{"HTTP 404", "HTTP 304", "compression", "the request failed: unexpected EOF", "the request failed: dial tcp"} {
		wantProblem(t, got[i], want)
	}
	if p := got[0].Snapshot.Problem; p != "HTTP 404" {
		t.Error(p)
	}
	opts := options()
	opts.Timeout = 200 * time.Millisecond
	got = fetchAll(opts, base+"/silent", base+"/slow-body")
	wantProblem(t, got[0], "timed out after 200ms")
	wantProblem(t, got[1], "timed out after 200ms")
}

func TestFetchCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var asked atomic.Int32
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 2 {
			cancel()
			<-r.Context().Done()
		}
	})
	got := Fetch(ctx, []Source{{N: 1, URL: base}, {N: 2, URL: base}, {N: 3, URL: base}}, options())
	if len(got) != 3 || got[0].Snapshot.Problem != "" || got[1].Snapshot.Problem != "cancelled" ||
		got[2].Snapshot.Problem != "cancelled" || got[2].Snapshot.N != 3 || asked.Load() != 2 {
		t.Errorf("%d requests, %+v", asked.Load(), got)
	}
}

func TestFetchTotal(t *testing.T) {
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			respond("application/pdf", strings.Repeat("a", 5000))(w, r)
			return
		}
		respond("text/plain", "small")(w, r)
	})
	size := func(got ...Fetched) (n int64) {
		for _, g := range got {
			for _, f := range g.Files {
				n += int64(len(f.Content))
			}
		}
		return n
	}
	opts := options()
	all := fetchAll(opts, base+"/a", base+"/big", base+"/c")
	opts.MaxTotalBytes = size(all...)
	if got := fetchAll(opts, base+"/a", base+"/big", base+"/c"); size(got...) != opts.MaxTotalBytes {
		t.Error("the total itself does not fit")
	}
	opts.MaxTotalBytes--
	got := fetchAll(opts, base+"/a", base+"/big", base+"/c")
	if got[0].Snapshot.Problem != "" || got[1].Snapshot.Problem != "" {
		t.Errorf("%+v", got)
	}
	wantProblem(t, got[2], "policy.web_snapshot_max_mb")

	opts.MaxTotalBytes = size(all[0], all[2])
	got = fetchAll(opts, base+"/a", base+"/big", base+"/c")
	wantProblem(t, got[1], "policy.web_snapshot_max_mb")
	wantProblem(t, got[1], "fewer or smaller sources")
	if !bytes.Equal(got[1].Body, all[1].Body) || got[2].Snapshot.Text != "small" || size(got...) != opts.MaxTotalBytes {
		t.Errorf("%+v", got)
	}
}
