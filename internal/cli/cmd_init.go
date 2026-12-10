package cli

import (
	"context"

	"github.com/singoesdeep/kalfa/internal/config/initfiles"
)

// newInitCmd is `kalfa init` (program.ts).
func newInitCmd(env *Env) *command {
	c := newCommand(env, "init", "Write a starter kalfa.yaml, kalfa.plan.json, and the agent skill")
	c.option("-f, --force", "overwrite existing files")
	c.setAction(func(_ context.Context, inv *Invocation) error {
		codexAvailable := initfiles.CodexOnPath(env.Cwd)
		files, err := initfiles.WriteStarterFiles(env.Cwd, inv.Bool("force"), codexAvailable)
		if err != nil {
			// The exception the TypeScript lets escape; Run prints it (ADR 0248).
			return err
		}
		for _, file := range files {
			if file.Written {
				writeString(env.Stdout, "wrote "+file.Path+"\n")
			} else {
				writeString(env.Stdout, "skipped "+file.Path+" (exists — pass --force to overwrite)\n")
			}
		}
		if !codexAvailable {
			writeString(env.Stdout,
				"\ncodex is not on PATH, so the reviewer in kalfa.yaml is claude (opus, read-only)\n"+
					"reviewing a claude builder (sonnet). That works, but a reviewer from a different\n"+
					"vendor catches more — install codex and switch the reviewer if you can.\n")
		}
		writeString(env.Stdout,
			"\nThe SKILL.md files let Claude Code and Codex drive kalfa for you: ask either\n"+
				"one to build something with kalfa and it will spec, plan and run it. Commit\n"+
				"them, so a teammate’s agent finds them too.\n\n"+
				"Next: edit kalfa.plan.json into real tasks, then `kalfa validate` and `kalfa run`.\n"+
				"Or skip the hand-editing: `kalfa spec \"<what you want built>\"`.\n")
		return nil
	})
	return c
}
