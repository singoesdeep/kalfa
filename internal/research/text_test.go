package research

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestHTMLText(t *testing.T) {
	for name, c := range map[string]struct{ page, title, text string }{
		"whole page": {"<!DOCTYPE html><html><head><title>A &amp; B\n page</title><style>p > a {}</style><meta name=x></head>" +
			"<body><h1>Limits</h1>\n<p>5&nbsp;MB &lt;= &eacute;</p><script>if (a<b) x('<p>no</p>')</script></body></html>",
			"A & B page", "Limits\n5 MB <= é"},
		"inline adds nothing":              {"<b>foo</b>, <i>b</i>ar", "", "foo, bar"},
		"white space":                      {"<p> a \n\t b </p>\n\n <p>c</p>", "", "a b\nc"},
		"br and blank lines":               {"a<br>b<br/><br><br><br>c<p><br>d", "", "a\nb\n\nc\n\nd"},
		"cells":                            {"<table><tr><th>a</th><td>b</td></tr><tr><td>c<td>d</table>e", "", "a b\nc d\ne"},
		"list":                             {"<ul><li>a<li>b</ul>c", "", "a\nb\nc"},
		"pre":                              {"x<pre>\n  a\r\n\n\n    <b>b</b>  c\n</pre>  y", "", "x\n  a\n\n\n    b  c\ny"},
		"quoted >":                         {`<a title="a > b" href='>'>x</a>y`, "", "xy"},
		"unquoted value and stray":         {`<a href=a/ don't "x>b</a>`, "", "b"},
		"comments":                         {"a<!-- <p> -- > b -->c<!-->d<!--->e<!-- --!>f<!---->g", "", "acdefg"},
		"declarations":                     {"<?xml version='1.0'?><!x>a</ >b</>c", "", "abc"},
		"lone <":                           {"1 < 2 <3 <", "", "1 < 2 <3 <"},
		"raw ends at own tag":              {"a<script>'</p></scripts><!--'</SCRIPT >b", "", "ab"},
		"raw tag in upper case":            {"a<STYLE>x</style>b", "", "ab"},
		"all dropped elements":             {"a<noscript><p>x</p></noscript><iframe>x</iframe><template>x<template>x</template>x</template>b", "", "ab"},
		"svg":                              {"a<svg><style/><title>x</title><svg/><svg>x</svg>x</svg>b<svg/>c", "", "abc"},
		"unclosed script":                  {"a<script>b</p>", "", "a"},
		"unclosed template":                {"a<template><p>b</p>", "", "a"},
		"unclosed comment":                 {"a<!-- b", "", "a"},
		"unclosed tag":                     {"a<p class='x", "", "a"},
		"head without an end tag":          {"<html><head><title>T</title><link rel=x><body>text", "T", "text"},
		"neither head end nor body":        {"<head><title>T</title><p>text", "T", "text"},
		"stray head":                       {"<p>a</p><head>b", "", "a\nb"},
		"header is not head":               {"<header>a</header>b", "", "a\nb"},
		"first title":                      {"<title></title><title>T</title><title>U</title><svg><title>V</title></svg>a", "T", "a"},
		"title is raw":                     {"<title>a <b> c</title>d", "a <b> c", "d"},
		"escaped markup is text":           {"&lt;script&gt;a&lt;/script&gt;", "", "<script>a</script>"},
		"HTML script does not close":       {"a<script/>b</script>c", "", "ac"},
		"a character reference is not NUL": {"a&#0;b", "", "a\uFFFDb"},
	} {
		title, text := htmlText(c.page, false)
		if title != c.title || text != c.text {
			t.Errorf("%s: title %q, text %q; want %q, %q", name, title, text, c.title, c.text)
		}
	}
	if _, text := htmlText("<head><title/><script src='x'/></head><p>a</p><template/>b", true); text != "a\nb" {
		t.Errorf("XHTML: %q", text)
	}
}

func TestDecode(t *testing.T) {
	for _, c := range []struct{ body, charset, want string }{
		{"\x93a\x94 \x80 \xe9 \x81\x00", "windows-1252", "“a” € é \uFFFD"},
		{"\x92", "ISO-8859-1", "’"},
		{"a\xffb\x00c é", "utf-8", "a\uFFFDbc é"},
		{"é\xe9", "", "é\uFFFD"},
		{"é", "koi8-r", "é"},
		{"\xEF\xBB\xBFé", "windows-1252", "é"},
	} {
		if got := decode([]byte(c.body), c.charset); got != c.want {
			t.Errorf("%q in %q: %q, want %q", c.body, c.charset, got, c.want)
		}
	}
}

func TestMetaCharset(t *testing.T) {
	for page, want := range map[string]string{
		`<META Charset="Windows-1252">`:                                            "Windows-1252",
		`<meta content='text/html; charset=latin1' http-equiv=Content-Type>`:       "latin1",
		`<meta name=x content="text/html; charset=latin1">`:                        "",
		`<!-- <meta charset=a> --><title><meta charset=b></title><meta charset=c>`: "c",
		strings.Repeat(" ", 1024) + `<meta charset=a>`:                             "",
		strings.Repeat(" ", 1010) + `<meta charset=a>`:                             "",
	} {
		if got := metaCharset([]byte(page)); got != want {
			t.Errorf("%s: %q, want %q", strings.TrimSpace(page), got, want)
		}
	}
}

// oddPages are malformed or tiring pages of about n repetitions.
func oddPages(n int) map[string]string {
	pages := map[string]string{"empty": "", "every byte": ""}
	for b := range 256 {
		pages["every byte"] += "<" + string([]byte{byte(b)}) + "&" + string([]byte{byte(b)})
	}
	for _, piece := range []string{"<", "</", "<!", "<!-", "<!--", "<!--a--", "-", "<!--a-->", "<p", "<p ", "<p a='", "<p a=\"b", "<p =", "<p>",
		"<script>", "<script></", "<script></script", "<title>", "<svg>", "<svg/>", "</svg>", "<template>", "<head>", "<pre>", "<pre>\n", "</pre>",
		"<br>", "<td>", "&", "&amp", "&#", "\x00", "<\x00p>", "\xff", "<\xe2", " ", "\n", "<meta charset='"} {
		pages[piece] = strings.Repeat(piece, n)
		pages["script, then "+piece] = "<script>" + strings.Repeat(piece, n)
		pages["svg, then "+piece] = "<svg>" + strings.Repeat(piece, n)
		pages["comment, then "+piece] = "<!--" + strings.Repeat(piece, n)
	}
	return pages
}

func TestOddPages(t *testing.T) {
	start := time.Now()
	for _, page := range oddPages(100_000) {
		for _, xml := range []bool{false, true} {
			htmlText(decode([]byte(page), metaCharset([]byte(page))), xml)
		}
	}
	// Linear work takes a few seconds at most; quadratic work takes minutes.
	if took := time.Since(start); took > 60*time.Second {
		t.Errorf("took %s", took)
	}
}

func FuzzHTMLText(f *testing.F) {
	for _, page := range oddPages(3) {
		f.Add([]byte(page))
	}
	f.Fuzz(func(t *testing.T, page []byte) {
		for _, xml := range []bool{false, true} {
			title, text := htmlText(decode(page, metaCharset(page)), xml)
			if !utf8.ValidString(text) || strings.Contains(text, "\x00") || strings.ContainsAny(title, "\r\n") {
				t.Errorf("title %q, text %q", title, text)
			}
		}
	})
}
