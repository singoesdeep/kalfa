package planning

import (
	"context"
	"strings"

	"github.com/singoesdeep/kalfa/internal/capability"
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/plan"
)

// Screens is what the planner is told about judging work on screen
// (docs/VISUAL.md V5). The zero value is a config that takes no screenshots.
type Screens struct {
	// Gates names the gates that declare image outputs.
	Gates []string
	// Design is whether the configured agents can make and review a task of
	// kind design.
	Design bool
}

// DetectScreens is the Screens of cfg, which may be nil. Without a gate that
// declares image outputs it is the zero value and no process is started. A nil
// probe is capability.ProbeCLI. When ctx ends during the detection Design is
// false, because what was detected then means nothing.
func DetectScreens(ctx context.Context, cfg *config.Config, probe capability.Probe) Screens {
	if cfg == nil {
		return Screens{}
	}
	declaring := gates.DeclaringImages(cfg.Gates)
	if len(declaring) == 0 {
		return Screens{}
	}
	var screens Screens
	for _, gate := range declaring {
		screens.Gates = append(screens.Gates, gate.Name)
	}
	caps := capability.Detect(ctx, *cfg, probe)
	if ctx.Err() != nil {
		return screens
	}
	_, err := capability.Pick(*cfg, caps, plan.Task{
		ID: "T1", Title: "A page", Kind: plan.KindDesign, Output: "web/", Criteria: []string{"it renders"},
	})
	screens.Design = err == nil
	return screens
}

const (
	screenStatement = "at 1280x800 the review page shows the source, the draft and the diff side by side, none narrower than 300 px"

	// designExample is a task plan.ParsePlan accepts as it stands.
	designExample = `{"id":"T1","title":"Lay out the review page","details":"...","deps":[],"kind":"design","output":"web/review/","criteria":["` + screenStatement + `"]}`
)

// section is the prompt's part about the screen, ending in a blank line; ""
// without gates.
func (s Screens) section() string {
	if len(s.Gates) == 0 {
		return ""
	}
	text := `### Work that is judged on screen
These gates take screenshots after a task: ` + bt + strings.Join(s.Gates, bt+", "+bt) + bt + `.
A reviewer that can open images looks at them.

- **Every task leaves a page that renders.** Split UI work that way: the
  screenshot gates run after each task, unless the task's ` + bt + `gates` + bt + ` field lists
  other gates. A task that leaves the page broken for a later one to fix fails.
- **Every task that changes what a user sees carries checkable statements about
  the screen**, for example "` + screenStatement + `".
`
	if s.Design {
		text += `- **A UI task whose every file lies in one directory should be ` + bt + `kind: design` + bt + `**, with
  that directory as ` + bt + `output` + bt + `, ending in ` + bt + `/` + bt + `, and the statements in ` + bt + `criteria` + bt + `.
  ` + bt + `output` + bt + ` is required, and nothing outside it may be written, tests and lockfiles
  included. At least one criterion is required. ` + bt + `review: false` + bt + ` is not allowed.
  For example:
  ` + designExample + `
- UI work that must touch other directories stays an ordinary task, without
  ` + bt + `kind` + bt + `, ` + bt + `output` + bt + ` or ` + bt + `criteria` + bt + `, and has the statements in ` + bt + `acceptance` + bt + `.
`
	} else {
		text += `- All UI work is ordinary tasks, with the statements in ` + bt + `acceptance` + bt + `. Do not use
  ` + bt + `kind: design` + bt + `: no configured agent can review such a task.
`
	}
	return text + "\n"
}
