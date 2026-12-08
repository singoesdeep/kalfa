package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/validation"
)

// ConfigError is a config or plan file that is missing, unparseable or
// invalid. Path is the resolved file the message is about.
type ConfigError struct {
	Message string
	Path    string
}

func (e *ConfigError) Error() string { return e.Message }

// defaultConfigNames are searched in order when no config is named.
var defaultConfigNames = []string{"kalfa.yaml", "kalfa.yml"}

// resolve stands in for node's path.resolve(cwd, p): an absolute p is kept,
// a relative one is joined to cwd, and the result is absolute and clean.
func resolve(cwd, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// exists reports whether path names anything, as existsSync does.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// FindConfigPath reproduces findConfigPath in src/config/load.ts.
func FindConfigPath(cwd, explicit string) string {
	if explicit != "" {
		return resolve(cwd, explicit)
	}
	for _, name := range defaultConfigNames {
		candidate := resolve(cwd, name)
		if exists(candidate) {
			return candidate
		}
	}
	return resolve(cwd, defaultConfigNames[0])
}

// LoadConfig reproduces loadConfig in src/config/load.ts: it returns the
// parsed config and the path it was read from, or a *ConfigError.
func LoadConfig(cwd, explicit string) (Config, string, error) {
	path := FindConfigPath(cwd, explicit)
	if !exists(path) {
		return Config{}, path, &ConfigError{
			Message: "no config at " + path + " — run `kalfa init` to write a starter one",
			Path:    path,
		}
	}

	// The text after the prefix is yaml.v3's, not the yaml package's (ADR 0158).
	raw, err := readYAMLFile(path)
	if err != nil {
		return Config{}, path, &ConfigError{Message: path + " is not valid YAML: " + err.Error(), Path: path}
	}

	cfg, issues := Parse(raw)
	if len(issues) > 0 {
		return Config{}, path, &ConfigError{Message: validation.FormatIssues(issues, path), Path: path}
	}
	return cfg, path, nil
}

// LoadPlan reproduces loadPlan in src/config/load.ts: a path ending in .json
// is read as JSON, any other as YAML.
func LoadPlan(cwd, planPath string) (plan.Plan, string, error) {
	path := resolve(cwd, planPath)
	if !exists(path) {
		return plan.Plan{}, path, &ConfigError{Message: "no plan at " + path, Path: path}
	}

	var raw any
	var err error
	if strings.HasSuffix(path, ".json") {
		raw, err = readJSONFile(path)
	} else {
		raw, err = readYAMLFile(path)
	}
	if err != nil {
		// The text after the prefix is Go's, not JSON.parse's or the yaml
		// package's (ADR 0158).
		return plan.Plan{}, path, &ConfigError{Message: path + " could not be parsed: " + err.Error(), Path: path}
	}

	p, issues := plan.ParsePlan(raw)
	if len(issues) > 0 {
		return plan.Plan{}, path, &ConfigError{Message: validation.FormatIssues(issues, path), Path: path}
	}
	return p, path, nil
}

// readJSONFile reads and decodes a JSON file as JSON.parse would.
func readJSONFile(path string) (any, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw any
	if err := json.Unmarshal(text, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// readYAMLFile reads and decodes a YAML file as the yaml package's parse
// would: an empty or comment-only document is null, and a second document is
// an error.
func readYAMLFile(path string) (any, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(text))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("source contains multiple documents")
	}
	untagTimestamps(&doc)
	var raw any
	if err := doc.Decode(&raw); err != nil {
		return nil, err
	}
	return normalizeYAML(raw), nil
}

// untagTimestamps makes every untagged scalar yaml.v3 would resolve to a
// time.Time a string, as the yaml package's YAML 1.2 core schema reads it.
func untagTimestamps(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.Style&yaml.TaggedStyle == 0 && n.ShortTag() == "!!timestamp" {
		n.Tag = "!!str"
	}
	for _, c := range n.Content {
		untagTimestamps(c)
	}
}

// normalizeYAML turns yaml.v3's decoded shapes into the ones JSON decoding
// gives and the schemas expect: every mapping becomes a map[string]any keyed
// as JavaScript would stringify the key. Numbers stay as yaml.v3 decodes them
// (int or float64); validation.Number accepts both.
func normalizeYAML(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			x[k] = normalizeYAML(val)
		}
		return x
	case map[any]any:
		m, _ := validation.AsObject(x)
		for k, val := range m {
			m[k] = normalizeYAML(val)
		}
		return m
	case []any:
		for i, val := range x {
			x[i] = normalizeYAML(val)
		}
		return x
	}
	return v
}
