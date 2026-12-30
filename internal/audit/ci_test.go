package audit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// describeSkipped renders a skipped command as `command | reason | source`.
func describeSkipped(skipped []Skipped) []string {
	out := []string{}
	for _, s := range skipped {
		out = append(out, s.Command+" | "+s.Reason+" | "+s.Source.String())
	}
	return out
}

func TestDetectCI(t *testing.T) {
	tests := []struct {
		name       string
		file       string
		content    string
		candidates []string
		skipped    []string
	}{
		{
			name: "matrix job, plain and block scalars, working directories",
			file: ".github/workflows/ci.yml",
			content: `on: push
defaults:
  run:
    working-directory: ./
jobs:
  test:
    strategy:
      matrix:
        go: [a, b]
    defaults:
      run:
        working-directory: api
    steps:
      - uses: actions/checkout@v4
      - run: go vet ./...
      - run: go test -run ${{ matrix.go && 'x' }} ./...
      - name: All
        working-directory: .\web\app/
        run: |
          # comment

          npm test   # not npm run lint
          npm run build -- \
            --prod
          npm run lint && \
            npm run typecheck
  root:
    steps:
      - run: go vet ./...
      - run: >-
          go test
          ./...
      - run: go build ./...
        working-directory: ../other
      - run: go test ./a
        working-directory: /srv
      - run: go test ./b
        working-directory: a/${{ matrix.dir }}
      - run: go test ./c
        working-directory: a/../..
      - run: go test ./d
        working-directory: C:\src
`,
			candidates: []string{
				"lint | go vet ./... | from .github/workflows/ci.yml line 29",
				"test | go test ./... | from .github/workflows/ci.yml line 31",
				`lint | cd "api" && go vet ./... | from .github/workflows/ci.yml line 15`,
				`lint | cd "web/app" && npm run lint | from .github/workflows/ci.yml line 25`,
				`typecheck | cd "web/app" && npm run typecheck | from .github/workflows/ci.yml line 26`,
				`build | cd "web/app" && npm run build -- --prod | from .github/workflows/ci.yml line 23`,
				`test | cd "web/app" && npm run test | from .github/workflows/ci.yml line 22`,
			},
			skipped: []string{
				"go test -run ${{ matrix.go && 'x' }} ./... | " + reasonSyntax + " | from .github/workflows/ci.yml line 16",
				"go build ./... | " + reasonDir + " | from .github/workflows/ci.yml line 33",
				"go test ./a | " + reasonDir + " | from .github/workflows/ci.yml line 35",
				"go test ./b | " + reasonDir + " | from .github/workflows/ci.yml line 37",
				"go test ./c | " + reasonDir + " | from .github/workflows/ci.yml line 39",
				"go test ./d | " + reasonDir + " | from .github/workflows/ci.yml line 41",
			},
		},
		{
			name: "what is not a check",
			file: ".github/workflows/release.yaml",
			content: `jobs:
  test:
    steps:
      - name: Test
        run: |
          git config --global user.name "CI"
          npm ci
          npm ci
          npm run deploy
          npm publish && npx eslint --fix .
`,
			candidates: []string{},
			skipped: []string{
				`git config --global user.name "CI" | ` + reasonUnrecognised + " | from .github/workflows/release.yaml line 6",
				"npm ci | " + reasonUnrecognised + " | from .github/workflows/release.yaml line 7",
				"npm run deploy | " + reasonUnrecognised + " | from .github/workflows/release.yaml line 9",
				"npm publish | " + reasonUnrecognised + " | from .github/workflows/release.yaml line 10",
				"npx eslint --fix . | " + reasonUnrecognised + " | from .github/workflows/release.yaml line 10",
			},
		},
		{
			name: "shell syntax",
			file: ".github/workflows/ci.yml",
			content: `jobs:
  a:
    steps:
      - run: |
          go test $PKG
          go test ./... | tee log
          go test ./... || true
          go test ./a; go test ./b
          go test ./a > log
          go test ./a &
          CGO_ENABLED=0 go build ./...
          (go vet ./...)
          cd web && npm test && npm run lint
          (cd web && npm run build && npm run e2e)
          format=x
      - run: |
          go vet ./a
          if true
          then go vet ./b
          fi
      - run: |
          cat <<EOF
          go vet ./c
          EOF
      - run: |
          echo "
          go vet ./d
          "
      - run: go vet ./e
        shell: pwsh
      - run: go vet ./f
        shell: bash -e {0}
`,
			candidates: []string{"lint | go vet ./f | from .github/workflows/ci.yml line 31"},
			skipped: []string{
				"go test $PKG | " + reasonSyntax + " | from .github/workflows/ci.yml line 5",
				"go test ./... | tee log | " + reasonSyntax + " | from .github/workflows/ci.yml line 6",
				"go test ./... || true | " + reasonSyntax + " | from .github/workflows/ci.yml line 7",
				"go test ./a; go test ./b | " + reasonSyntax + " | from .github/workflows/ci.yml line 8",
				"go test ./a > log | " + reasonSyntax + " | from .github/workflows/ci.yml line 9",
				"go test ./a & | " + reasonSyntax + " | from .github/workflows/ci.yml line 10",
				"CGO_ENABLED=0 go build ./... | " + reasonSyntax + " | from .github/workflows/ci.yml line 11",
				"(go vet ./...) | " + reasonSyntax + " | from .github/workflows/ci.yml line 12",
				"cd web | " + reasonUnrecognised + " | from .github/workflows/ci.yml line 13",
				"npm test | " + reasonAfterCd + " | from .github/workflows/ci.yml line 13",
				"npm run lint | " + reasonAfterCd + " | from .github/workflows/ci.yml line 13",
				"(cd web | " + reasonSyntax + " | from .github/workflows/ci.yml line 14",
				"npm run build | " + reasonAfterCd + " | from .github/workflows/ci.yml line 14",
				"npm run e2e) | " + reasonSyntax + " | from .github/workflows/ci.yml line 14",
				"format=x | " + reasonSyntax + " | from .github/workflows/ci.yml line 15",
				"go vet ./a\nif true\nthen go vet ./b\nfi | " + reasonBlock + " | from .github/workflows/ci.yml line 17",
				"cat <<EOF\ngo vet ./c\nEOF | " + reasonBlock + " | from .github/workflows/ci.yml line 22",
				"echo \"\ngo vet ./d\n\" | " + reasonBlock + " | from .github/workflows/ci.yml line 26",
				"go vet ./e | runs in the shell pwsh, not in bash or sh | from .github/workflows/ci.yml line 29",
			},
		},
		{
			// The shell drops the backslash, so `\--fix` is `--fix` to the tool.
			name: "backslash escapes",
			file: ".github/workflows/ci.yml",
			content: `jobs:
  a:
    steps:
      - run: |
          eslint . \--fix
          prettier --check \--write .
          jest --\watch
          eslint . "--fix\
          "
          go run ./cmd/de\ploy-lint
          go test -run "a\"b" ./...
          go vet \
            ./...
`,
			candidates: []string{"lint | go vet ./... | from .github/workflows/ci.yml line 12"},
			skipped: []string{
				`eslint . \--fix | ` + reasonSyntax + " | from .github/workflows/ci.yml line 5",
				`prettier --check \--write . | ` + reasonSyntax + " | from .github/workflows/ci.yml line 6",
				`jest --\watch | ` + reasonSyntax + " | from .github/workflows/ci.yml line 7",
				`eslint . "--fix" | ` + reasonUnrecognised + " | from .github/workflows/ci.yml line 8",
				`go run ./cmd/de\ploy-lint | ` + reasonSyntax + " | from .github/workflows/ci.yml line 10",
				`go test -run "a\"b" ./... | ` + reasonSyntax + " | from .github/workflows/ci.yml line 11",
			},
		},
		{
			name: "directory of the whole workflow",
			file: ".github/workflows/ci.yml",
			content: `defaults:
  run:
    working-directory: web
jobs:
  a:
    steps:
      - run: npm test
`,
			candidates: []string{`test | cd "web" && npm run test | from .github/workflows/ci.yml line 7`},
			skipped:    []string{},
		},
		{
			name: "gitlab",
			file: ".gitlab-ci.yml",
			content: `stages: [test]
.setup: &setup
  - npm ci
unit:
  stage: test
  script:
    - *setup
    - npm test
    - |
      npm run lint
      npm run build
e2e:
  script: npx playwright test
bun:
  script: [bun test]
`,
			candidates: []string{
				"lint | npm run lint | from .gitlab-ci.yml line 10",
				"build | npm run build | from .gitlab-ci.yml line 11",
				"test | bun test | from .gitlab-ci.yml line 15",
				"test | npm run test | from .gitlab-ci.yml line 8",
				"e2e | npx playwright test | from .gitlab-ci.yml line 13",
			},
			skipped: []string{"npm ci | " + reasonUnrecognised + " | from .gitlab-ci.yml line 3"},
		},
		{
			name: "circleci",
			file: ".circleci/config.yml",
			content: `version: 2.1
jobs:
  build:
    steps:
      - checkout
      - run: cargo test
      - run:
          name: gofmt
          working_directory: tools
          command: go run ./gofmtcheck
      - when:
          condition: true
          steps:
            - run:
                command: |
                  cargo clippy
                  cargo publish
      - run:
          working_directory: ~/other
          command: cargo build
`,
			candidates: []string{
				"lint | cargo clippy | from .circleci/config.yml line 16",
				"test | cargo test | from .circleci/config.yml line 6",
				`format | cd "tools" && go run ./gofmtcheck | from .circleci/config.yml line 10`,
			},
			skipped: []string{
				"cargo publish | " + reasonUnrecognised + " | from .circleci/config.yml line 17",
				"cargo build | " + reasonDir + " | from .circleci/config.yml line 20",
			},
		},
		{
			name: "azure",
			file: "azure-pipelines.yml",
			content: `steps:
  - script: dotnet build
stages:
  - stage: a
    jobs:
      - job: b
        steps:
          - bash: go run ./tools/x
            displayName: Lint
            workingDirectory: src
          - script: dotnet test
            workingDirectory: $(Build.SourcesDirectory)
          - task: PowerShell@2
            inputs:
              script: dotnet test --blame
          - script: dotnet nuget push
`,
			candidates: []string{
				"build | dotnet build | from azure-pipelines.yml line 2",
				`lint | cd "src" && go run ./tools/x | from azure-pipelines.yml line 8`,
			},
			skipped: []string{
				"dotnet test | " + reasonDir + " | from azure-pipelines.yml line 11",
				"dotnet nuget push | " + reasonUnrecognised + " | from azure-pipelines.yml line 16",
			},
		},
		{
			name:       "malformed",
			file:       ".github/workflows/ci.yml",
			content:    "jobs:\n  a: [\n",
			candidates: []string{},
			skipped:    []string{" | " + reasonUnparsed + " | from .github/workflows/ci.yml"},
		},
		{name: "empty", file: ".gitlab-ci.yml", candidates: []string{}, skipped: []string{}},
		{
			name:       "unexpected shapes",
			file:       ".github/workflows/ci.yml",
			content:    "defaults: 1\njobs:\n  a: x\n  b: {steps: 3}\n  c: {steps: [1, {run: [go test]}, {run: }]}\n",
			candidates: []string{},
			skipped:    []string{},
		},
		{
			name:       "a list that holds itself",
			file:       ".gitlab-ci.yml",
			content:    "a:\n  script: &a\n    - go test\n    - *a\n",
			candidates: []string{"test | go test | from .gitlab-ci.yml line 3"},
			skipped:    []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates, skipped, err := DetectCI(fixture(t, map[string]string{tt.file: tt.content}))
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "candidates", describe(candidates), tt.candidates)
			equal(t, "skipped", describeSkipped(skipped), tt.skipped)
			if candidates == nil || skipped == nil {
				t.Error("a list is nil")
			}
		})
	}
}

func TestDetectCIReportsEachMalformedFile(t *testing.T) {
	_, skipped, err := DetectCI(fixture(t, map[string]string{
		".github/workflows/a.yml": "a: [",
		".gitlab-ci.yml":          "a: [",
	}))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "skipped", describeSkipped(skipped), []string{
		" | " + reasonUnparsed + " | from .github/workflows/a.yml",
		" | " + reasonUnparsed + " | from .gitlab-ci.yml",
	})
}

func TestDiscoverMerges(t *testing.T) {
	project, candidates, skipped, err := Discover(fixture(t, map[string]string{
		"go.mod":         "module x\n",
		"package.json":   "{\n\"scripts\": {\n\"test\": \"vitest run\",\n\"build\": \"tsc\"\n}\n}\n",
		"pnpm-lock.yaml": "",
		"Makefile":       "lint:\n\ttrue\n",
		"azure-pipelines.yml": `steps:
  - script: pnpm install
  - script: pnpm test
  - script: make lint
  - script: go test -race ./...
  - script: go build ./...
  - script: go vet ./...
    workingDirectory: sub
`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "candidates", describe(candidates), []string{
		"lint | make lint | from azure-pipelines.yml line 4, from Makefile line 1",
		`lint | cd "sub" && go vet ./... | from azure-pipelines.yml line 7`,
		// CI vets another directory, so the default stays.
		"lint | go vet ./... | language default (go.mod)",
		"build | go build ./... | from azure-pipelines.yml line 6, language default (go.mod)",
		"build | pnpm run build | from package.json line 4",
		// CI tests with go too, so `go test ./...` is dropped.
		"test | go test -race ./... | from azure-pipelines.yml line 5",
		"test | pnpm run test | from azure-pipelines.yml line 3, from package.json line 3",
	})
	equal(t, "skipped", describeSkipped(skipped), []string{
		"pnpm install | " + reasonUnrecognised + " | from azure-pipelines.yml line 2",
	})
	if len(project.Languages) != 2 {
		t.Errorf("languages: %v", project.Languages)
	}
}

func TestDiscoverUnreadableRoot(t *testing.T) {
	if _, _, _, err := Discover(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("no error")
	}
}

func TestDiscoverThisRepository(t *testing.T) {
	root := filepath.Join("..", "..")
	const workflow = ".github/workflows/ci.yml"
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(workflow)))
	if err != nil {
		t.Fatal(err)
	}
	_, candidates, skipped, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	for run, kind := range map[string]Kind{
		"go vet ./...":                       KindLint,
		"go test ./...":                      KindTest,
		"go run ./internal/tools/gofmtcheck": KindFormat,
	} {
		i := slices.IndexFunc(candidates, func(c Candidate) bool { return c.Run == run && c.Dir == "" })
		if i < 0 {
			t.Errorf("%s is no candidate", run)
			continue
		}
		source := candidates[i].Sources[0]
		if candidates[i].Kind != kind || source.File != workflow || !strings.HasSuffix(lines(data)[source.Line-1], "run: "+run) {
			t.Errorf("%s: %s %s", run, candidates[i].Kind, source)
		}
	}
	for _, c := range candidates {
		if strings.Contains(c.Run, "git config") {
			t.Errorf("%s is a candidate", c.Run)
		}
	}
	if !slices.ContainsFunc(skipped, func(s Skipped) bool { return strings.HasPrefix(s.Command, "git config --global") }) {
		t.Error("git config is not skipped")
	}
}
