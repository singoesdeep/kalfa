package research

import (
	"fmt"
	"strings"
)

// HostRules say which hosts may be fetched. They are policy.web_allow and
// policy.web_deny: lists of globs in which `*` matches any run of characters,
// dots included, and everything else is literal. `example.com` matches only
// itself and `*.example.com` only its subdomains.
type HostRules struct {
	Allow, Deny []string
}

// Refusal is why a host may not be fetched, or empty when it may. The host is
// a name or address without a port. Letter case and a trailing dot make no
// difference. Deny wins over Allow, and an empty Allow allows every host.
func (r HostRules) Refusal(host string) string {
	host = canonicalHost(host)
	matches := func(globs []string) bool {
		for _, glob := range globs {
			if matchGlob(canonicalHost(glob), host) {
				return true
			}
		}
		return false
	}
	switch {
	case matches(r.Deny):
		return fmt.Sprintf("host `%s` is denied by policy.web_deny", host)
	case len(r.Allow) > 0 && !matches(r.Allow):
		return fmt.Sprintf("host `%s` is not in policy.web_allow", host)
	}
	return ""
}

func canonicalHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// matchGlob is whether the whole text matches a glob whose only wildcard is
// `*`. It takes the first place each piece fits, which is enough because the
// pieces between two stars may be anywhere.
func matchGlob(glob, text string) bool {
	pieces := strings.Split(glob, "*")
	if len(pieces) == 1 {
		return glob == text
	}
	text, ok := strings.CutPrefix(text, pieces[0])
	if !ok {
		return false
	}
	last := len(pieces) - 1
	for _, piece := range pieces[1:last] {
		if _, text, ok = strings.Cut(text, piece); !ok {
			return false
		}
	}
	return strings.HasSuffix(text, pieces[last])
}
