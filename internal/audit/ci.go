package audit

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// The reasons a command in a CI file is not run.
const (
	reasonUnrecognised = "not recognised as a check"
	reasonSyntax       = "uses CI expressions or shell syntax"
	reasonBlock        = "part of a script with a heredoc, a compound command or a string over several lines"
	reasonAfterCd      = "runs after a cd on the same line"
	reasonDir          = "runs in a directory that is outside the repository or only known in CI"
	reasonUnreadable   = "the CI file could not be read"
	reasonUnparsed     = "the CI file could not be parsed as YAML"
)

// Discover is everything the files of a repository say: Detect and DetectCI,
// with the commands they both find made one. It runs nothing.
func Discover(root string) (Project, []Candidate, []Skipped, error) {
	project, others, err := Detect(root)
	if err != nil {
		return Project{}, nil, nil, err
	}
	ci, skipped, err := DetectCI(root)
	if err != nil {
		return Project{}, nil, nil, err
	}
	return project, mergeWithCI(ci, others), skipped, nil
}

// mergeWithCI adds the other candidates to those of the CI files. A command
// in both keeps its CI sources first. A language default is dropped when CI
// has its own way to do the same: `go test -race ./...` for `go test ./...`.
func mergeWithCI(ci, others []Candidate) []Candidate {
	merged := slices.Clone(ci)
	var rest []Candidate
	for _, c := range others {
		if i := slices.IndexFunc(ci, func(m Candidate) bool { return m.Dir == c.Dir && m.Run == c.Run }); i >= 0 {
			merged[i].Sources = slices.Concat(merged[i].Sources, c.Sources)
			continue
		}
		replaced := c.IsDefault() && slices.ContainsFunc(ci, func(m Candidate) bool {
			return m.Kind == c.Kind && m.Dir == c.Dir && tokenize(m.Run)[0] == tokenize(c.Run)[0]
		})
		if !replaced {
			rest = append(rest, c)
		}
	}
	byDirAndRun := func(a, b Candidate) int {
		if d := strings.Compare(a.Dir, b.Dir); d != 0 {
			return d
		}
		return strings.Compare(a.Run, b.Run)
	}
	slices.SortFunc(merged, byDirAndRun)
	slices.SortFunc(rest, byDirAndRun)
	all := append(merged, rest...)
	slices.SortStableFunc(all, func(a, b Candidate) int {
		return slices.Index(KindOrder, a.Kind) - slices.Index(KindOrder, b.Kind)
	})
	return all
}

// DetectCI reads the commands in the CI files under root. Those recognised
// as checks are candidates and all others are skipped, with the reason. It
// runs nothing.
//
// A CI file that cannot be read or parsed is a Skipped without a command.
// The only error is a root that cannot be read.
func DetectCI(root string) ([]Candidate, []Skipped, error) {
	t, err := walk(root)
	if err != nil {
		return nil, nil, err
	}
	c := &ciCommands{skipped: []Skipped{}}
	workflows := t.files(".github/workflows", "*.yml", "*.yaml")
	slices.Sort(workflows)
	for _, name := range workflows {
		c.readFile(t, ".github/workflows", name, c.github)
	}
	for _, name := range t.files("", ".gitlab-ci.yml") {
		c.readFile(t, "", name, c.gitlab)
	}
	for _, name := range t.files(".circleci", "config.yml") {
		c.readFile(t, ".circleci", name, c.circle)
	}
	for _, name := range t.files("", "azure-pipelines.yml") {
		c.readFile(t, "", name, c.azure)
	}
	return mergeCandidates(c.candidates), c.skipped, nil
}

// ciCommands collects what the CI files run.
type ciCommands struct {
	file       string
	candidates []Candidate
	skipped    []Skipped
}

// readFile gives each YAML document of a CI file to visit.
func (c *ciCommands) readFile(t *tree, dir, name string, visit func(doc *yaml.Node)) {
	c.file = path.Join(dir, name)
	data, err := os.ReadFile(filepath.Join(t.root, filepath.FromSlash(c.file)))
	if err != nil {
		c.skip("", reasonUnreadable, 0)
		return
	}
	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			c.skip("", reasonUnparsed, 0)
			return
		}
		if len(doc.Content) > 0 {
			docs = append(docs, doc.Content[0])
		}
	}
	for _, doc := range docs {
		visit(doc)
	}
}

// skip records a command once, and a file that gave none once per file.
func (c *ciCommands) skip(command, reason string, line int) {
	source := Source{File: c.file, Line: line}
	if !slices.ContainsFunc(c.skipped, func(s Skipped) bool {
		return s.Command == command && (command != "" || s.Source.File == c.file)
	}) {
		c.skipped = append(c.skipped, Skipped{Command: command, Reason: reason, Source: source})
	}
}

// step is a script in a CI file and what its surroundings say about it.
type step struct {
	script           *yaml.Node
	name, dir, shell string
}

// github reads jobs.*.steps[].run of a workflow.
func (c *ciCommands) github(doc *yaml.Node) {
	workflow := child(child(doc, "defaults"), "run")
	for _, job := range values(child(doc, "jobs")) {
		defaults := child(child(job, "defaults"), "run")
		for _, s := range items(child(job, "steps")) {
			inherited := func(key string) string {
				for _, from := range []*yaml.Node{s, defaults, workflow} {
					if value := text(child(from, key)); value != "" {
						return value
					}
				}
				return ""
			}
			c.add(step{
				script: child(s, "run"),
				name:   text(child(s, "name")),
				dir:    inherited("working-directory"),
				shell:  inherited("shell"),
			})
		}
	}
}

// gitlab reads the script of each job, which is any top-level mapping with
// one.
func (c *ciCommands) gitlab(doc *yaml.Node) {
	// A script may hold lists, which GitLab flattens to a depth of ten. The
	// limit also ends a list that holds itself.
	var add func(script *yaml.Node, depth int)
	add = func(script *yaml.Node, depth int) {
		c.add(step{script: script})
		if depth < 10 {
			for _, item := range items(script) {
				add(item, depth+1)
			}
		}
	}
	for _, job := range values(doc) {
		add(child(job, "script"), 0)
	}
}

// circle reads the run steps of jobs and of reusable commands, also those
// nested in a `when`.
func (c *ciCommands) circle(doc *yaml.Node) {
	eachItem(doc, func(item *yaml.Node) {
		run := child(item, "run")
		c.add(step{script: run})
		c.add(step{
			script: child(run, "command"),
			name:   text(child(run, "name")),
			dir:    text(child(run, "working_directory")),
			shell:  text(child(run, "shell")),
		})
	})
}

// azure reads script and bash steps, which stages, jobs, deployment
// strategies and template conditions nest at different depths.
func (c *ciCommands) azure(doc *yaml.Node) {
	eachItem(doc, func(item *yaml.Node) {
		for _, key := range []string{"script", "bash"} {
			c.add(step{
				script: child(item, key),
				name:   text(child(item, "displayName")),
				dir:    text(child(item, "workingDirectory")),
			})
		}
	})
}

// shellSyntax are the characters that make a command more than its words. The
// backslash is one because classify does not unescape: the shell would run
// `eslint \--fix` as `eslint --fix`.
const shellSyntax = "$`|;><&\\"

var (
	// compoundStart begins a line that opens a shell construct whose body is
	// on other lines.
	compoundStart  = regexp.MustCompile(`^((if|for|while|until|case|select|function)([\s;(]|$)|\{|[\w-]+\s*\(\s*\))`)
	assignment     = regexp.MustCompile(`^[A-Za-z_]\w*\+?=`)
	managerTest    = regexp.MustCompile(`^(npm|pnpm|yarn) test( |$)`)
	changesTheDir  = []string{"cd", "pushd", "popd"}
	acceptedShells = []string{"bash", "sh"}
)

// add sorts the commands of a step into candidates and skipped ones. A
// script that is not a scalar has none.
func (c *ciCommands) add(s step) {
	script := text(s.script)
	if strings.TrimSpace(script) == "" {
		return
	}
	// The line of the script's first line, and whether the lines after it
	// are lines of the file too.
	line, literal := s.script.Line, s.script.Style&yaml.LiteralStyle != 0
	block := literal || s.script.Style&yaml.FoldedStyle != 0
	if block {
		line++
	}

	if shell := strings.Fields(s.shell); len(shell) > 0 && !slices.Contains(acceptedShells, path.Base(shell[0])) {
		c.skip(strings.TrimSpace(script), "runs in the shell "+shell[0]+", not in bash or sh", line)
		return
	}
	commands, complete := splitScript(script)
	if (block || strings.Contains(strings.TrimSpace(script), "\n")) && opensConstruct(script) || !complete {
		c.skip(strings.TrimSpace(script), reasonBlock, line)
		return
	}

	dir, dirOK := cleanDir(s.dir)
	for _, parts := range commands {
		afterCd := false
		for _, part := range parts {
			at := line
			if literal {
				at += part.line
			}
			kind, ok := classify(part.text, s.name)
			switch {
			case part.grouped || strings.ContainsAny(part.text, shellSyntax) || assignment.MatchString(part.text):
				c.skip(part.text, reasonSyntax, at)
			case afterCd:
				c.skip(part.text, reasonAfterCd, at)
			case !ok:
				c.skip(part.text, reasonUnrecognised, at)
			case !dirOK:
				c.skip(part.text, reasonDir, at)
			default:
				c.candidates = append(c.candidates, Candidate{
					Kind: kind,
					Dir:  dir,
					// The form package.json scripts have, so that the two merge.
					Run:     managerTest.ReplaceAllString(part.text, "$1 run test$2"),
					Sources: []Source{{File: c.file, Line: at}},
				})
			}
			// Anywhere in the part: `(cd web` and `x; cd web` move too.
			afterCd = afterCd || slices.ContainsFunc(tokenize(part.text), func(token string) bool {
				return slices.Contains(changesTheDir, strings.Trim(token, "(;"))
			})
		}
	}
}

// opensConstruct reports whether a script of several lines has a heredoc or
// a compound command. Its lines are then not commands of their own.
func opensConstruct(script string) bool {
	for _, line := range strings.Split(script, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "#") && (strings.Contains(line, "<<") || compoundStart.MatchString(line)) {
			return true
		}
	}
	return false
}

// cleanDir is a step's working directory relative to the root, empty for the
// root itself. It is false for one that is not a fixed directory inside the
// repository.
func cleanDir(dir string) (string, bool) {
	dir = strings.ReplaceAll(strings.TrimSpace(dir), `\`, "/")
	if dir == "" {
		return "", true
	}
	// A colon is a drive, and a quote would end the one in
	// Candidate.Command.
	if strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, "~") || strings.ContainsAny(dir, "$:\"`%\n") {
		return "", false
	}
	dir = path.Clean(dir)
	if dir == ".." || strings.HasPrefix(dir, "../") {
		return "", false
	}
	if dir == "." {
		dir = ""
	}
	return dir, true
}

// part is one command of a script line, between its `&&`.
type part struct {
	text string
	// 0-based line of the script it starts on.
	line int
	// Has a parenthesis outside quotes.
	grouped bool
}

// splitScript splits a script into its lines and each line at `&&`, leaving
// out comments and blank lines. A line goes on after a backslash, `&&` or
// `|` at its end. Spaces outside quotes are made one. It is false when a
// quoted string does not end on its line, because what follows is then text
// and not commands.
func splitScript(script string) ([][]part, bool) {
	var commands [][]part
	var parts []part
	var current part
	var b strings.Builder
	line := 0
	endPart := func() {
		if current.text = strings.TrimSpace(b.String()); current.text != "" {
			parts = append(parts, current)
		}
		current = part{}
		b.Reset()
	}
	write := func(s string) {
		if strings.TrimSpace(b.String()) == "" {
			current.line = line
		}
		b.WriteString(s)
	}

	var quote byte
	joined := false // the last thing on the line is `&&`
	for i := 0; i < len(script); i++ {
		ch := script[i]
		rest := script[i:]
		atWordStart := b.Len() == 0 || strings.HasSuffix(b.String(), " ")
		blank := ch == ' ' || ch == '\t' || ch == '\r'
		if !blank && ch != '\n' && ch != '#' && !strings.HasPrefix(rest, "\\\n") {
			joined = false
		}
		switch {
		case strings.HasPrefix(rest, "\\\n") && quote != '\'':
			line++
			i++
		case ch == '\n':
			if quote != 0 {
				return nil, false
			}
			if !joined && !strings.HasSuffix(strings.TrimSpace(b.String()), "|") {
				endPart()
				if len(parts) > 0 {
					commands = append(commands, parts)
					parts = nil
				}
			}
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			line++
		case strings.HasPrefix(rest, "${{") && strings.Contains(rest, "}}"):
			// An expression has its own quotes and `&&`.
			end := strings.Index(rest, "}}") + len("}}")
			write(rest[:end])
			line += strings.Count(rest[:end], "\n")
			i += end - 1
		case ch == '\\' && quote != '\'' && len(rest) > 1:
			write(rest[:2])
			i++
		case quote != 0:
			if ch == quote {
				quote = 0
			}
			write(rest[:1])
		case ch == '"' || ch == '\'':
			quote = ch
			write(rest[:1])
		case blank:
			if !atWordStart {
				b.WriteByte(' ')
			}
		case ch == '#' && atWordStart:
			if end := strings.IndexByte(rest, '\n'); end >= 0 {
				i += end - 1
			} else {
				i = len(script)
			}
		case strings.HasPrefix(rest, "&&"):
			endPart()
			joined = true
			i++
		default:
			if ch == '(' || ch == ')' {
				current.grouped = true
			}
			write(rest[:1])
		}
	}
	endPart()
	if len(parts) > 0 {
		commands = append(commands, parts)
	}
	return commands, quote == 0
}

// resolve follows an alias to what it stands for.
func resolve(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// child is the value of key in a mapping, and nil for anything else.
func child(n *yaml.Node, key string) *yaml.Node {
	if n = resolve(n); n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return resolve(n.Content[i+1])
		}
	}
	return nil
}

// values are the values of a mapping, in the order of the file.
func values(n *yaml.Node) []*yaml.Node {
	if n = resolve(n); n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	var found []*yaml.Node
	for i := 1; i < len(n.Content); i += 2 {
		found = append(found, resolve(n.Content[i]))
	}
	return found
}

// items are the items of a sequence.
func items(n *yaml.Node) []*yaml.Node {
	if n = resolve(n); n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	var found []*yaml.Node
	for _, item := range n.Content {
		found = append(found, resolve(item))
	}
	return found
}

// eachItem calls visit for the items of every sequence at any depth. It does
// not follow aliases: what they stand for is visited where it is written.
func eachItem(n *yaml.Node, visit func(item *yaml.Node)) {
	for _, c := range n.Content {
		if n.Kind == yaml.SequenceNode {
			visit(c)
		}
		eachItem(c, visit)
	}
}

// text is the value of a scalar, and empty for anything else.
func text(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return ""
	}
	return n.Value
}
