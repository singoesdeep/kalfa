package runner

import (
	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/gates"
	"github.com/singoesdeep/kalfa/internal/plan"
	"github.com/singoesdeep/kalfa/internal/prompts"
)

// The builder takes and looks at its own screenshots (docs/VISUAL.md V3,
// ADR 0365).

// builderScreenshots is what the builder's prompt says about the task's gates
// that declare images: shots, for the section on them, and commands, which is
// gateCommands with the port each such gate was given filled in. The ports are
// held until release. A command cannot look at an image, and without a port
// there is no command to give, so then shots is empty and commands unchanged.
func (r *Runner) builderScreenshots(by maker, taskGates []config.Gate, gateCommands []string) (commands []string, shots []prompts.ScreenshotGate, release func()) {
	var releases []func()
	release = func() {
		for _, let := range releases {
			let()
		}
	}
	if by.invoker.Provider() == config.ProviderCommand {
		return gateCommands, nil, release
	}
	commands = append([]string{}, gateCommands...)
	for i, gate := range taskGates {
		if len(gates.DeclaringImages([]config.Gate{gate})) == 0 {
			continue
		}
		shot := prompts.ScreenshotGate{Name: gate.Name, Outputs: gate.Outputs}
		if gate.Serve != nil {
			port, let, err := r.holdPort()
			if err != nil {
				release()
				return gateCommands, nil, func() {}
			}
			releases = append(releases, let)
			gate = gates.WithPort(gate, port)
			shot.Port, shot.ServeCommand, shot.ReadyURL = port, gate.Serve.Run, gate.Serve.ReadyURL
		}
		shot.Command = gate.Run
		commands[i] = gate.Run
		shots = append(shots, shot)
	}
	return commands, shots, release
}

// removeLeftScreenshots deletes the outputs a builder left by running the
// commands of the task's image-declaring gates itself. They are not its work,
// and for a product task they would be stray files.
func removeLeftScreenshots(dir string, task plan.Task, taskGates []config.Gate) {
	var keep func(rel string) bool
	if task.IsProduct() {
		root := outputRoot(task)
		keep = func(rel string) bool { return underOutput(dir, root, rel) }
	}
	gates.RemoveLeftOutputs(dir, gates.DeclaringImages(taskGates), keep)
}
