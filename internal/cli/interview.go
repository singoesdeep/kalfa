package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/singoesdeep/kalfa/internal/agents"
	"github.com/singoesdeep/kalfa/internal/jsstr"
	"github.com/singoesdeep/kalfa/internal/planning"
)

// runInterview is runInterview (program.ts), shared by `spec` and `plan`:
// every question at once, each with a default, then never again. Answers
// are read a line at a time from env.Stdin; an empty line, or the end of
// input, takes the suggestion (ADR 0262). spend receives the interview's cost.
func runInterview(ctx context.Context, env *Env, planner agents.Invoker, goal, cwd string,
	enabled bool, maxQuestions int, spend func(costUsd float64)) ([]planning.Answer, error) {
	if !enabled {
		return []planning.Answer{}, nil
	}

	writeString(env.Stdout, "reading the repository...\n")
	questions, costUsd, err := planning.AskQuestions(ctx, planner, goal, cwd, maxQuestions)
	if err != nil {
		return nil, err
	}
	spend(costUsd)

	if len(questions) == 0 {
		writeString(env.Stdout, "no questions — the repository and goal were clear enough.\n\n")
		return []planning.Answer{}, nil
	}

	plural := "s"
	if len(questions) == 1 {
		plural = ""
	}
	writeString(env.Stdout, "\n"+strconv.Itoa(len(questions))+" question"+plural+". "+
		"Press Enter to accept the suggested answer.\nThis is the only time you will be asked.\n\n")

	var in *bufio.Reader
	if env.Stdin != nil {
		in = bufio.NewReader(env.Stdin)
	}
	answers := make([]planning.Answer, 0, len(questions))
	for i, q := range questions {
		writeString(env.Stdout, strconv.Itoa(i+1)+". "+q.Question+"\n")
		if q.Why != "" {
			writeString(env.Stdout, "   why: "+q.Why+"\n")
		}
		writeString(env.Stdout, "   ["+q.Suggested+"] > ")
		line, err := readLine(in)
		if err != nil {
			return nil, err
		}
		reply := jsstr.Trim(line)
		answer := reply
		if answer == "" {
			answer = q.Suggested
		}
		answers = append(answers, planning.Answer{Question: q.Question, Answer: answer, Defaulted: reply == ""})
		writeString(env.Stdout, "\n")
	}
	return answers, nil
}

// readLine is one line of in without its line ending. The end of input is
// an empty line; nil in is an input that has already ended.
func readLine(in *bufio.Reader) (string, error) {
	if in == nil {
		return "", nil
	}
	line, err := in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	line = strings.TrimSuffix(line, "\n")
	return strings.TrimSuffix(line, "\r"), nil
}
