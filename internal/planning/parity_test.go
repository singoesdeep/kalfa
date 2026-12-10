package planning

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

var generateParityDir = filepath.Join("..", "..", "testdata", "parity", "generate")

// generateParityCase is one entry of testdata/parity/generate/cases.json. A
// key the case leaves out decodes to its zero value, which PlanPrompt takes
// as the TypeScript's undefined.
type generateParityCase struct {
	Name string `json:"name"`
	Fn   string `json:"fn"`
	Args struct {
		Goal         string `json:"goal"`
		MaxQuestions int    `json:"maxQuestions"`
		Answers      []struct {
			Question  string `json:"question"`
			Answer    string `json:"answer"`
			Defaulted bool   `json:"defaulted"`
		} `json:"answers"`
		Repair string `json:"repair"`
		Spec   string `json:"spec"`
	} `json:"args"`
}

// TestGenerateParity compares InterviewPrompt, PlanPrompt and SpecPrompt with the
// TypeScript goldens byte for byte.
func TestGenerateParity(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(generateParityDir, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []generateParityCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("generate/cases.json has no cases")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join(generateParityDir, c.Name+".expected.txt"))
			if err != nil {
				t.Fatal(err)
			}
			var got string
			switch c.Fn {
			case "interview":
				got = InterviewPrompt(c.Args.Goal, c.Args.MaxQuestions)
			case "plan":
				answers := make([]Answer, len(c.Args.Answers))
				for i, a := range c.Args.Answers {
					answers[i] = Answer{Question: a.Question, Answer: a.Answer, Defaulted: a.Defaulted}
				}
				got = PlanPrompt(c.Args.Goal, answers, c.Args.Repair, c.Args.Spec)
			case "spec":
				answers := make([]Answer, len(c.Args.Answers))
				for i, a := range c.Args.Answers {
					answers[i] = Answer{Question: a.Question, Answer: a.Answer, Defaulted: a.Defaulted}
				}
				got = SpecPrompt(c.Args.Goal, answers, c.Args.Repair)
			default:
				t.Fatalf("unknown fn %q", c.Fn)
			}
			if got != string(want) {
				t.Fatalf("%s differs from the golden\n--- got ---\n%s\n--- want ---\n%s", c.Name, got, want)
			}
		})
	}
}
