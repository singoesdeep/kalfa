package cli

import "strconv"

// defaultPanelPort is DEFAULT_PANEL_PORT of src/panel/command.ts.
const defaultPanelPort = 4517

// newPanelCmd is `kalfa panel` (program.ts).
func newPanelCmd(env *Env) *command {
	c := newCommand(env, "panel", "Serve a local web panel for this repository on 127.0.0.1")
	c.option("--port <n>", "port to listen on; 0 picks a free one").withDefault(strconv.Itoa(defaultPanelPort))
	c.setAction(notPorted(env, "panel"))
	return c
}
