package research

import (
	"strings"
	"testing"
	"time"
)

func TestHostRules(t *testing.T) {
	const denied, notAllowed = "is denied by policy.web_deny", "is not in policy.web_allow"
	for _, c := range []struct {
		allow, deny, host, want string
	}{
		{"", "", "example.com", ""},
		{"example.com", "", "example.com", ""},
		{"example.com", "", "www.example.com", notAllowed},
		{"example.com", "", "example.com.evil.test", notAllowed},
		{"*.example.com", "", "a.b.example.com", ""},
		{"*.example.com", "", "example.com", notAllowed},
		{"*.example.com", "", "badexample.com", notAllowed},
		{"*.Example.com", "", "WWW.eXample.COM.", ""},
		{"", "X.com", "x.COM", denied},
		{"", "x.com", "x.com.", denied},
		{"", "x.com.", "x.com", denied},
		{"example.com", "*", "example.com", denied},
		{"*.example.com", "ads.example.com", "ads.example.com", denied},
		{"*.example.com", "ads.example.com", "docs.example.com", ""},
		{"docs.*.org", "", "docs.python.org", ""},
		{"docs.*.org", "", "docs.org", notAllowed},
		{"a*a", "", "a", notAllowed},
		{"*b*b", "", "ab", notAllowed},
		{"*a*b*", "", "xxaxxbxx", ""},
		{"example.com", "", "examplexcom", notAllowed},
		{"exampl?.com", "", "example.com", notAllowed},
		{"127.0.0.*", "", "127.0.0.1", ""},
	} {
		got := HostRules{Allow: strings.Fields(c.allow), Deny: strings.Fields(c.deny)}.Refusal(c.host)
		if (c.want == "") != (got == "") || !strings.HasSuffix(got, c.want) {
			t.Errorf("allow %q, deny %q, host %s: %q, want %q", c.allow, c.deny, c.host, got, c.want)
		}
	}
	if got := (HostRules{Allow: []string{}, Deny: []string{"x.com"}}).Refusal("X.com"); got != "host `x.com` is denied by policy.web_deny" {
		t.Error(got)
	}
	if got := (HostRules{Allow: []string{"y.com"}}).Refusal("x.com"); got != "host `x.com` is not in policy.web_allow" {
		t.Error(got)
	}
}

func TestManyStarsAreFast(t *testing.T) {
	start := time.Now()
	if matchGlob(strings.Repeat("*a", 1000)+"b", strings.Repeat("a", 100_000)) {
		t.Error("matches")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
}
