package research

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	fetchTimeout = 20 * time.Second
	maxRedirects = 5
	maxPageBytes = 5 * 1024 * 1024
)

// FetchOptions are the limits of Fetch.
type FetchOptions struct {
	Rules HostRules
	// MaxTotalBytes caps the bytes of all files to commit together. It is
	// taken as it is: 0 leaves room for none.
	MaxTotalBytes int64
	UserAgent     string
	// Timeout is for one source with its redirects and its body; 0 is 20 s.
	Timeout time.Duration
	// Now is the clock for the time in the header; nil is time.Now.
	Now func() time.Time
}

// File is a file to commit, its name relative to the snapshot directory of
// the task.
type File struct {
	Name    string
	Content []byte
}

// Fetched is what Fetch got for one source.
type Fetched struct {
	Snapshot Snapshot
	// Body is the response body without its transfer compression. It is nil
	// when no whole page came, and is there for a source that only
	// FetchOptions.MaxTotalBytes left out.
	Body []byte
	// Files are the files to commit, none for a source with a problem.
	Files []File
}

// Fetch gets the sources, one after another, and gives one result for each,
// in their order. What goes wrong with a source is the Problem of its
// snapshot. When ctx ends, the sources that are left are `cancelled`.
//
// The text file of a source, `<n>.txt`, has a header that Snapshot.Text does
// not have. A source that is not text is kept beside it as `<n>.pdf` or
// `<n>.bin`.
func Fetch(ctx context.Context, sources []Source, opts FetchOptions) []Fetched {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, MaxResponseHeaderBytes: 1 << 20}
	defer transport.CloseIdleConnections()
	return fetchThrough(ctx, transport, sources, opts)
}

// fetchThrough is Fetch with the transport given, so that tests can give a
// server on 127.0.0.1 any host name.
func fetchThrough(ctx context.Context, transport http.RoundTripper, sources []Source, opts FetchOptions) []Fetched {
	if opts.Timeout == 0 {
		opts.Timeout = fetchTimeout
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	f := fetcher{opts: opts, client: http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return refusal(fmt.Sprintf("more than %d redirects", maxRedirects))
			}
			return opts.Rules.checkURL(req.URL)
		},
	}}
	var total int64
	out := make([]Fetched, 0, len(sources))
	for _, s := range sources {
		got, err := f.fetch(ctx, s)
		if err != nil {
			got = Fetched{Snapshot: Snapshot{Problem: err.Error()}}
		}
		got.Snapshot.N, got.Snapshot.URL = s.N, s.URL
		var size int64
		for _, file := range got.Files {
			size += int64(len(file.Content))
		}
		if len(got.Files) > 0 && size > opts.MaxTotalBytes-total {
			got.Files = nil
			got.Snapshot = Snapshot{N: s.N, URL: s.URL, ContentType: got.Snapshot.ContentType,
				Problem: "its snapshot does not fit in policy.web_snapshot_max_mb, the limit for all sources of the task together; use fewer or smaller sources"}
		} else {
			total += size
		}
		out = append(out, got)
	}
	return out
}

// refusal is a reason of Kalfa's own not to go on with a source.
type refusal string

func (r refusal) Error() string { return string(r) }

// checkURL is why a URL may not be requested, a refusal, or nil.
func (r HostRules) checkURL(u *url.URL) error {
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return refusal(fmt.Sprintf("only http and https are fetched, not `%s`", excerpt(u.Scheme)))
	case u.User != nil:
		return refusal("a URL with a user name or password is not fetched")
	case u.Hostname() == "":
		return refusal("the URL has no host")
	}
	host := asciiHost(u)
	if host == "" {
		return refusal(fmt.Sprintf("`%s` is not a valid host name", excerpt(u.Hostname())))
	}
	if reason := r.Refusal(host); reason != "" {
		return refusal(reason)
	}
	return nil
}

// asciiHost is the host that a request for the URL connects to, or empty when
// the name is invalid. An international name is converted on the way there,
// `ｅxample.com` to example.com, and comparing the rules with what the URL says
// would let it past them. net/http does not export its conversion, so this
// asks a transport where it would connect to; it never does.
func asciiHost(u *url.URL) string {
	if isASCII(u.Hostname()) {
		return u.Hostname()
	}
	var host string
	probe := http.Transport{DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
		host, _, _ = net.SplitHostPort(addr)
		return nil, errors.New("not connecting")
	}}
	resp, err := probe.RoundTrip(&http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "http", Host: u.Host}, Header: http.Header{}})
	if err == nil {
		resp.Body.Close()
	}
	if !isASCII(host) {
		return ""
	}
	return host
}

type fetcher struct {
	client http.Client
	opts   FetchOptions
}

// fetch gets one source. The error is its problem, on one line.
func (f *fetcher) fetch(parent context.Context, s Source) (Fetched, error) {
	if parent.Err() != nil {
		return Fetched{}, refusal("cancelled")
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return Fetched{}, refusal("the URL is not valid")
	}
	if err := f.opts.Rules.checkURL(u); err != nil {
		return Fetched{}, err
	}
	ctx, cancel := context.WithTimeout(parent, f.opts.Timeout)
	defer cancel()
	page, err := f.get(ctx, u)
	if err == nil {
		return f.keep(s, page), nil
	}
	var refused refusal
	switch {
	case errors.As(err, &refused):
		return Fetched{}, refused
	case parent.Err() != nil:
		return Fetched{}, refusal("cancelled")
	case ctx.Err() != nil:
		return Fetched{}, refusal(fmt.Sprintf("timed out after %s", f.opts.Timeout))
	}
	// The URL is reported beside the problem.
	var inURL *url.Error
	if errors.As(err, &inURL) {
		err = inURL.Err
	}
	return Fetched{}, refusal("the request failed: " + excerpt(err.Error()))
}

type page struct {
	finalURL    string
	contentType string
	body        []byte
}

func (f *fetcher) get(ctx context.Context, u *url.URL) (page, error) {
	req := (&http.Request{Method: http.MethodGet, URL: u, Header: http.Header{"User-Agent": {f.opts.UserAgent}}}).WithContext(ctx)
	resp, err := f.client.Do(req)
	if err != nil {
		return page{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return page{}, refusal(fmt.Sprintf("HTTP %d", resp.StatusCode))
	}
	// The transport asks for gzip and undoes it. A server that compresses in
	// another way was not asked to, and its bytes would pass for text.
	switch encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))); encoding {
	case "br", "zstd", "deflate", "compress", "gzip", "x-gzip":
		return page{}, refusal(fmt.Sprintf("the server sent a compression Kalfa did not ask for: %s", encoding))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if len(body) > maxPageBytes {
		return page{}, refusal("larger than 5 MB")
	}
	if err != nil {
		return page{}, err
	}
	return page{finalURL: resp.Request.URL.String(), contentType: resp.Header.Get("Content-Type"), body: body}, nil
}

// keep makes the snapshot of a page and the files to commit for it.
func (f *fetcher) keep(s Source, p page) Fetched {
	kind, charset := mediaType(p.contentType)
	if !strings.Contains(kind, "/") || kind == "application/octet-stream" {
		// The charset that comes with it is a guess, not what the page says.
		kind, _ = mediaType(http.DetectContentType(p.body))
	}
	got := Fetched{Snapshot: Snapshot{ContentType: kind}, Body: p.body}
	var title, text string
	switch {
	case kind == "text/html" || kind == "application/xhtml+xml":
		if charset == "" {
			charset = metaCharset(p.body)
		}
		title, text = htmlText(decode(p.body, charset), kind == "application/xhtml+xml")
		got.Snapshot.Text = text
	case isText(kind):
		text = decode(p.body, charset)
		got.Snapshot.Text = text
	default:
		got.Snapshot.Binary = true
		name := fmt.Sprintf("%d.bin", s.N)
		if kind == "application/pdf" {
			name = fmt.Sprintf("%d.pdf", s.N)
		}
		got.Files = append(got.Files, File{Name: name, Content: p.body})
		text = fmt.Sprintf("This source is a file of type %s without text to show, kept as %s.\n", kind, name)
	}

	var b bytes.Buffer
	line := func(name, value string) { fmt.Fprintf(&b, "%s: %s\n", name, oneLine(value)) }
	line("Source", s.URL)
	line("Final URL", p.finalURL)
	if title != "" {
		line("Title", title)
	}
	line("Content-Type", kind)
	line("Fetched", f.opts.Now().UTC().Format(time.RFC3339))
	b.WriteString("---\n")
	b.WriteString(text)
	got.Files = append([]File{{Name: fmt.Sprintf("%d.txt", s.N), Content: b.Bytes()}}, got.Files...)
	return got
}

// isText is whether a type that is not HTML is kept as text.
func isText(kind string) bool {
	switch kind {
	case "application/json", "application/xml", "application/javascript", "application/yaml":
		return true
	}
	return strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "+json") || strings.HasSuffix(kind, "+xml")
}
