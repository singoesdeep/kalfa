package cli

import (
	"context"
	"os"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/panel"
)

// defaultPanelPort is DEFAULT_PANEL_PORT of src/panel/command.ts.
const defaultPanelPort = panel.DEFAULT_PANEL_PORT

// newPanelCmd is `kalfa panel` (program.ts).
func newPanelCmd(env *Env) *command {
	c := newCommand(env, "panel", "Serve a local web panel for this repository on 127.0.0.1")
	c.option("--port <n>", "port to listen on; 0 picks a free one").withDefault(strconv.Itoa(defaultPanelPort))
	c.setAction(func(ctx context.Context, inv *Invocation) error {
		return panelAction(ctx, env, inv)
	})
	return c
}

// panelAction serves the panel until the first SIGINT or SIGTERM relayed
// through env.NotifySignals (or ctx) ends it. As with `status --watch`
// (ADR 0256), the first signal cancels and stops the relay, so a second one
// has its default effect. Jobs re-run this same binary.
func panelAction(ctx context.Context, env *Env, inv *Invocation) error {
	port, _ := inv.String("port")
	cliInvocation, err := panel.DefaultCLI()
	if err != nil {
		return err
	}

	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	signals := make(chan os.Signal, 1)
	stop := env.NotifySignals(signals)
	defer stop()
	go func() {
		select {
		case <-signals:
			stop()
			cancel()
		case <-ctx.Done():
		}
	}()

	code := panel.RunPanelCommand(ctx, panel.CommandOptions{
		Cwd:     env.Cwd,
		Port:    port,
		Version: Version,
		CLI:     cliInvocation,
		Write: func(text string) {
			if strings.HasPrefix(text, "kalfa: ") {
				writeString(env.Stderr, text)
			} else {
				writeString(env.Stdout, text)
			}
		},
	})
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}
