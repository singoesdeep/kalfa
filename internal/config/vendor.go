package config

// VendorWarning is what SameVendorWarning returns: a one-line claim and the
// lines that follow it.
type VendorWarning struct {
	Detail string
	Lines  []string
}

// SameVendorWarning ports sameVendorWarning from src/doctor/doctor.ts: the
// same-vendor warning, shared by `doctor` and `validate`. It returns nil
// when there is no reviewer or it is from another vendor. internal/doctor
// (G4) must use this rather than define its own copy.
//
// Still a warning, never a failure: a claude reviewer is a supported setup
// and real review. It is weaker, because a model from the same vendor tends
// to share the builder's blind spots — and the identical model, reviewing
// what it would itself have written, is the weakest case of all.
func SameVendorWarning(cfg Config) *VendorWarning {
	builder := cfg.Agents.Builder
	reviewer := cfg.Agents.Reviewer
	if reviewer == nil || reviewer.Provider != builder.Provider {
		return nil
	}

	name := func(m *string) string {
		if m == nil {
			return "the CLI default"
		}
		return *m
	}
	model := func(m *string) string {
		if m == nil {
			return ""
		}
		return *m
	}
	w := &VendorWarning{
		Detail: "builder and reviewer are the same vendor (" + builder.Provider + ") — a same-vendor review is weaker.",
	}
	if model(builder.Model) == model(reviewer.Model) {
		w.Lines = []string{
			"They are also the same model (" + name(builder.Model) + "): the weakest case — the reviewer " +
				"shares whatever misunderstanding produced the bug.",
			"Use a different model for the reviewer at least (e.g. builder sonnet, reviewer opus); " +
				"a different vendor is better if you have one.",
		}
	} else {
		w.Lines = []string{
			"Different models (" + name(builder.Model) + " builds, " + name(reviewer.Model) + " reviews) help.",
			"A different vendor is still better if you have one.",
		}
	}
	return w
}
