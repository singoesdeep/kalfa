package cli

// newQueueCmd is `kalfa queue` and its subcommands (queue.ts). queue itself
// has no action: bare, it prints its help to stderr and exits 1.
func newQueueCmd(env *Env) *command {
	queue := newCommand(env, "queue", "Manage kalfa.queue.json, the goals the autopilot works through")

	add := newCommand(env, "add", "Append a pending goal and print its id")
	add.argument("<goal>", "the sentence the planner gets")
	add.option("--spec <path>", "repository path to a document the planner must follow")
	add.setAction(notPorted(env, "queue add"))
	queue.addCommand(add)

	list := newCommand(env, "list", "Show the queued goals and their status")
	list.option("--json", "print the queue file as JSON")
	list.setAction(notPorted(env, "queue list"))
	queue.addCommand(list)

	remove := newCommand(env, "remove", "Remove a pending goal from the queue")
	remove.argument("<id>", "goal id, e.g. G1")
	remove.setAction(notPorted(env, "queue remove"))
	queue.addCommand(remove)

	skip := newCommand(env, "skip", "Mark a pending goal skipped")
	skip.argument("<id>", "goal id, e.g. G1")
	skip.setAction(notPorted(env, "queue skip"))
	queue.addCommand(skip)

	return queue
}
