package research

import (
	"html"
	"strings"
	"unicode"
	"unicode/utf8"
)

// htmlText is the title and the visible text of an HTML page. xml is whether
// the page is XHTML, where any element may close itself, as in `<script/>`.
//
// The page is untrusted: it is read once from start to end, without recursion,
// and whatever is not closed runs to the end of the page.
func htmlText(page string, xml bool) (title, text string) {
	z := tokenizer{src: strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(page), xml: xml}
	var w textWriter
	// Only what comes before the body can be the head.
	inHead, inBody := false, false
	for {
		tok, ok := z.next()
		if !ok {
			return title, w.String()
		}
		if tok.kind == textToken {
			if !inHead {
				w.text(html.UnescapeString(tok.data))
			}
			continue
		}
		start := tok.kind == startTag
		switch name := tok.data; {
		case name == "head":
			inHead = start && !inBody && !(xml && tok.selfClosing)
			inBody = inBody || !start
			continue
		case start && name != "html" && !headElements[name]:
			// `</head>` is optional: what cannot be in the head ends it.
			inHead, inBody = false, true
		}
		switch name := tok.data; {
		case start && name == "title":
			if content := z.content(tok); title == "" {
				title = oneLine(html.UnescapeString(content))
			}
		case start && dropped[name]:
			z.drop(tok)
		case name == "br":
			w.newline()
		case name == "td" || name == "th":
			w.space()
		case name == "pre":
			w.line()
			if !start {
				w.pre = max(w.pre-1, 0)
			} else if !(xml && tok.selfClosing) {
				w.pre++
				// A newline right after the tag is not part of the text.
				if strings.HasPrefix(z.src[z.pos:], "\n") {
					z.pos++
				}
			}
		case blocks[name]:
			w.line()
		}
	}
}

func set(names string) map[string]bool {
	m := map[string]bool{}
	for _, name := range strings.Fields(names) {
		m[name] = true
	}
	return m
}

var (
	// headElements are the elements that can be in the head.
	headElements = set("base basefont bgsound link meta title noscript noframes style script template")
	// dropped are the elements whose content is not visible text.
	dropped = set("script style noscript template svg iframe")
	// rawText are the elements whose content has no tags: only their own end
	// tag ends them.
	rawText = set("script style noscript iframe title")
	// blocks are the elements that begin and end a line.
	blocks = set(`p div section article header footer nav main aside ul ol li table tr
		h1 h2 h3 h4 h5 h6 blockquote pre dl dt dd figure figcaption form hr`)
)

// textWriter lays out the text: it collapses white space and blank lines
// except in pre.
type textWriter struct {
	out strings.Builder
	pre int
	// What stands between the text so far and the next: this many newlines
	// at least, or else a space.
	newlines int
	spaced   bool
	// How many newlines the text so far ends in.
	ending int
}

// line makes the next text begin a line.
func (w *textWriter) line() { w.newlines = max(w.newlines, 1) }

// newline breaks the line. Two in a row leave a blank line, and more do not
// leave more.
func (w *textWriter) newline() { w.newlines = min(max(w.newlines, w.ending)+1, 2) }

func (w *textWriter) space() { w.spaced = true }

// flush writes what stands before the next text.
func (w *textWriter) flush() {
	if w.out.Len() > 0 {
		if w.newlines == 0 && w.ending == 0 && w.spaced {
			w.out.WriteByte(' ')
		}
		for ; w.ending < w.newlines; w.ending++ {
			w.out.WriteByte('\n')
		}
	}
	w.newlines, w.spaced = 0, false
}

func (w *textWriter) text(text string) {
	if text == "" {
		return
	}
	if w.pre > 0 {
		w.flush()
		w.out.WriteString(text)
		rest := strings.TrimRight(text, "\n")
		if rest != "" {
			w.ending = 0
		}
		w.ending += len(text) - len(rest)
		return
	}
	for _, r := range text {
		if unicode.IsSpace(r) {
			w.space()
			continue
		}
		w.flush()
		w.out.WriteRune(r)
		w.ending = 0
	}
}

func (w *textWriter) String() string {
	return strings.TrimLeft(strings.TrimRightFunc(w.out.String(), unicode.IsSpace), "\n")
}

type tokenKind int

const (
	textToken tokenKind = iota
	startTag
	endTag
)

type token struct {
	kind tokenKind
	// data is the text with its entities, or the name of the tag in lower case.
	data        string
	selfClosing bool
	// attrs are the attributes, for a meta tag only.
	attrs map[string]string
}

// tokenizer splits a page into text and tags. It skips comments, the doctype
// and other declarations. Every step moves pos past all that it looked at, so
// the work is linear.
type tokenizer struct {
	src string
	pos int
	xml bool
}

// next is the next text or tag, and false at the end.
func (z *tokenizer) next() (token, bool) {
	for z.pos < len(z.src) {
		rest := z.src[z.pos:]
		if rest[0] != '<' {
			return z.upToTag(0), true
		}
		switch {
		case len(rest) > 1 && isLetter(rest[1]):
			z.pos++
			if tok, ok := z.tag(startTag); ok {
				return tok, true
			}
		case len(rest) > 2 && rest[1] == '/' && isLetter(rest[2]):
			z.pos += 2
			if tok, ok := z.tag(endTag); ok {
				return tok, true
			}
		case strings.HasPrefix(rest, "<!--"):
			z.pos += len("<!--")
			z.comment()
		case len(rest) > 1 && (rest[1] == '!' || rest[1] == '?'), len(rest) > 2 && rest[1] == '/':
			if i := strings.IndexByte(rest, '>'); i >= 0 {
				z.pos += i + 1
			} else {
				z.pos = len(z.src)
			}
		default:
			return z.upToTag(1), true
		}
	}
	return token{}, false
}

// upToTag is the text up to the next `<`, not looking at the first skip bytes.
func (z *tokenizer) upToTag(skip int) token {
	start, end := z.pos, len(z.src)
	if i := strings.IndexByte(z.src[start+skip:], '<'); i >= 0 {
		end = start + skip + i
	}
	z.pos = end
	return token{kind: textToken, data: z.src[start:end]}
}

// comment skips a comment whose `<!--` was read. As in browsers, `<!-->` and
// `<!--->` are whole comments and `--!>` ends one too.
func (z *tokenizer) comment() {
	for _, end := range []string{">", "->"} {
		if strings.HasPrefix(z.src[z.pos:], end) {
			z.pos += len(end)
			return
		}
	}
	for {
		i := strings.Index(z.src[z.pos:], "--")
		if i < 0 {
			z.pos = len(z.src)
			return
		}
		z.pos += i
		for _, end := range []string{"-->", "--!>"} {
			if strings.HasPrefix(z.src[z.pos:], end) {
				z.pos += len(end)
				return
			}
		}
		z.pos++
	}
}

// tag reads a tag from its name to its `>`. It is false when the page ends
// before the tag does.
func (z *tokenizer) tag(kind tokenKind) (token, bool) {
	tok := token{kind: kind, data: strings.ToLower(z.until(" \t\n\f/>"))}
	if tok.data == "meta" {
		tok.attrs = map[string]string{}
	}
	for {
		slash := false
		for z.pos < len(z.src) && strings.IndexByte(" \t\n\f/", z.src[z.pos]) >= 0 {
			slash = z.src[z.pos] == '/'
			z.pos++
		}
		if z.pos == len(z.src) {
			return token{}, false
		}
		if z.src[z.pos] == '>' {
			z.pos++
			tok.selfClosing = slash
			return tok, true
		}
		// A name may begin with `=`, so that every round moves on.
		start := z.pos
		z.pos++
		z.until(" \t\n\f/>=")
		name, value := z.src[start:z.pos], ""
		z.white()
		if strings.HasPrefix(z.src[z.pos:], "=") {
			z.pos++
			z.white()
			value = z.value()
		}
		if tok.attrs != nil {
			if name = strings.ToLower(name); tok.attrs[name] == "" {
				tok.attrs[name] = value
			}
		}
	}
}

func (z *tokenizer) value() string {
	if z.pos == len(z.src) {
		return ""
	}
	quote := z.src[z.pos]
	if quote != '"' && quote != '\'' {
		return z.until(" \t\n\f>")
	}
	z.pos++
	value := z.until(string(rune(quote)))
	z.pos = min(z.pos+1, len(z.src))
	return value
}

// until reads up to one of the characters, or to the end.
func (z *tokenizer) until(chars string) string {
	start := z.pos
	for z.pos < len(z.src) && strings.IndexByte(chars, z.src[z.pos]) < 0 {
		z.pos++
	}
	return z.src[start:z.pos]
}

func (z *tokenizer) white() {
	for z.pos < len(z.src) && strings.IndexByte(" \t\n\f", z.src[z.pos]) >= 0 {
		z.pos++
	}
}

// content reads the content of a raw text element whose start tag was read,
// and its end tag.
func (z *tokenizer) content(start token) string {
	if z.xml && start.selfClosing {
		return ""
	}
	from := z.pos
	for {
		i := strings.Index(z.src[z.pos:], "</")
		if i < 0 {
			z.pos = len(z.src)
			return z.src[from:]
		}
		end := z.pos + i
		z.pos = end + len("</")
		after := z.pos + len(start.data)
		if after < len(z.src) && strings.EqualFold(z.src[z.pos:after], start.data) && strings.IndexByte(" \t\n\f/>", z.src[after]) >= 0 {
			z.tag(endTag)
			return z.src[from:end]
		}
	}
}

// drop skips the content of an element whose start tag was read, and its end
// tag. A template and an svg can have others of their kind inside.
func (z *tokenizer) drop(start token) {
	if rawText[start.data] {
		z.content(start)
		return
	}
	// In an svg, as in XML, elements may close themselves.
	svg := start.data == "svg"
	closed := func(tok token) bool { return tok.selfClosing && (svg || z.xml) }
	if closed(start) {
		return
	}
	for depth := 1; depth > 0; {
		tok, ok := z.next()
		switch {
		case !ok:
			return
		case tok.kind == textToken || closed(tok):
		case tok.data == start.data && tok.kind == endTag:
			depth--
		case tok.kind == endTag:
		case tok.data == start.data:
			depth++
		case rawText[tok.data] && !(svg && tok.data == "title"):
			z.content(tok)
		}
	}
}

func isLetter(c byte) bool { return 'a' <= c|0x20 && c|0x20 <= 'z' }

// oneLine is a text on one line, for a value of the header of a snapshot.
func oneLine(text string) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(text, "\uFFFD")), " ")
}

// metaCharset is the charset that an HTML page names in a meta tag in its
// first 1024 bytes, or empty.
func metaCharset(page []byte) string {
	z := tokenizer{src: string(page[:min(len(page), 1024)])}
	for {
		tok, ok := z.next()
		if !ok {
			return ""
		}
		if tok.kind != startTag {
			continue
		}
		switch tok.data {
		case "script", "style", "title":
			z.content(tok)
		case "meta":
			if charset := strings.TrimSpace(tok.attrs["charset"]); charset != "" {
				return charset
			}
			if strings.EqualFold(strings.TrimSpace(tok.attrs["http-equiv"]), "content-type") {
				if _, charset := mediaType(tok.attrs["content"]); charset != "" {
					return charset
				}
			}
		}
	}
}

// mediaType is the type and the charset of a Content-Type, in lower case.
// Unlike mime.ParseMediaType it makes do with malformed parameters.
func mediaType(header string) (kind, charset string) {
	parts := strings.Split(strings.ToLower(header), ";")
	for _, param := range parts[1:] {
		name, value, _ := strings.Cut(param, "=")
		if strings.TrimSpace(name) == "charset" && charset == "" {
			charset = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return oneLine(parts[0]), charset
}

// windows1252 is what the bytes 0x80 to 0x9F mean in windows-1252. The other
// bytes are the code points of the same number. Five have no meaning.
var windows1252 = [32]rune{
	0x20AC, 0xFFFD, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0xFFFD, 0x017D, 0xFFFD,
	0xFFFD, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0xFFFD, 0x017E, 0x0178,
}

// decode is a body as UTF-8 without NUL characters. Bytes that are invalid in
// the charset become U+FFFD. As in browsers, ISO-8859-1 and US-ASCII are read
// as windows-1252 and a UTF-8 byte order mark outweighs the charset. Every
// charset that is not known is read as UTF-8.
func decode(body []byte, charset string) string {
	text, marked := strings.CutPrefix(string(body), "\uFEFF")
	var b strings.Builder
	b.Grow(len(text))
	switch strings.ToLower(charset) {
	case "windows-1252", "cp1252", "x-cp1252", "iso-8859-1", "iso8859-1", "iso_8859-1", "latin1", "latin-1", "l1", "us-ascii", "ascii":
		if marked {
			break
		}
		for _, c := range body {
			switch {
			case c == 0:
			case 0x80 <= c && c < 0xA0:
				b.WriteRune(windows1252[c-0x80])
			default:
				b.WriteRune(rune(c))
			}
		}
		return b.String()
	}
	for _, r := range text {
		if r != 0 {
			b.WriteRune(r) // utf8.RuneError for an invalid byte
		}
	}
	return b.String()
}

func isASCII(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return r >= utf8.RuneSelf }) < 0
}
