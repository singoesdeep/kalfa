package cli

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/singoesdeep/kalfa/internal/browser"
)

// newSnapCmd is `kalfa snap <url>` (docs/VISUAL.md V3).
func newSnapCmd(env *Env) *command {
	c := newCommand(env, "snap", "Take a screenshot of a page with a browser found on this machine")
	c.argument("<url>", "the page: an http, https or file URL")
	c.option("--out <file>", "the .png file to write (default: .kalfa-shots/<name>.png, named after the URL's path)").withParser(parsePNG)
	c.option("--size <WxH>", "window size in pixels").withDefault("1280x800").withParser(parseSnapSize)
	c.option("--wait-ms <n>", "how much time the page's timers get before the picture").withDefault("0").withParser(parseWaitMs)
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		return snapAction(ctx, env, inv)
	})
	return c
}

type snapSize struct{ width, height int }

var snapSizePattern = regexp.MustCompile(`^([0-9]+)x([0-9]+)$`)

// The largest --size side and --wait-ms.
const (
	maxSnapSide   = 10000
	maxSnapWaitMs = 600000
)

// parseSnapSize is "<width>x<height>", as a snapSize.
func parseSnapSize(value string) (any, error) {
	invalid := &invalidArgument{"expected <width>x<height>, each from 1 to 10000"}
	m := snapSizePattern.FindStringSubmatch(value)
	if m == nil {
		return nil, invalid
	}
	width, errW := strconv.Atoi(m[1])
	height, errH := strconv.Atoi(m[2])
	if errW != nil || errH != nil || min(width, height) < 1 || max(width, height) > maxSnapSide {
		return nil, invalid
	}
	return snapSize{width, height}, nil
}

// parseWaitMs is a number of milliseconds, as a time.Duration.
func parseWaitMs(value string) (any, error) {
	ms, err := strconv.Atoi(value)
	if !digitsPattern.MatchString(value) || err != nil || ms > maxSnapWaitMs {
		return nil, &invalidArgument{"expected an integer from 0 to 600000"}
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// parsePNG refuses a file the browser's PNG would be misnamed in.
func parsePNG(value string) (any, error) {
	if !strings.HasSuffix(value, ".png") {
		return nil, &invalidArgument{"expected a file name that ends in .png"}
	}
	return value, nil
}

// parsedOption is an option's parsed value: a default is still a string.
func parsedOption(inv *Invocation, name string, parse func(string) (any, error)) (any, error) {
	value, _ := inv.Value(name)
	if text, ok := value.(string); ok {
		return parse(text)
	}
	return value, nil
}

var snapNameSeparators = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// defaultSnapOut is where the picture of u goes without --out.
func defaultSnapOut(u *url.URL) string {
	name := strings.Trim(snapNameSeparators.ReplaceAllString(u.Path, "-"), "-.")
	if name == "" {
		name = "index"
	}
	return ".kalfa-shots/" + name + ".png"
}

func snapAction(ctx context.Context, env *Env, inv *Invocation) error {
	size, err := parsedOption(inv, "size", parseSnapSize)
	if err != nil {
		return err
	}
	wait, err := parsedOption(inv, "waitMs", parseWaitMs)
	if err != nil {
		return err
	}
	page := inv.Args[0]
	out, given := inv.String("out")
	if !given {
		u, err := url.Parse(page)
		if err != nil {
			return fail(env, "not a URL: "+err.Error())
		}
		out = defaultSnapOut(u)
	}

	find := env.FindBrowser
	if find == nil {
		find = browser.Finder{}.Find
	}
	found, err := find()
	if err != nil {
		return fail(env, err.Error())
	}
	ctx, stop := cancelOnInterrupt(ctx, env)
	defer stop()
	opts := browser.Options{URL: page, Out: resolveIn(env.Cwd, out)}
	if s, ok := size.(snapSize); ok {
		opts.Width, opts.Height = s.width, s.height
	}
	opts.Wait, _ = wait.(time.Duration)
	if err := browser.Shoot(ctx, found, opts); err != nil {
		return fail(env, err.Error())
	}
	writeString(env.Stdout, "wrote "+out+"\n")
	return nil
}
