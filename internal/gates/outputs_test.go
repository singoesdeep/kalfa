package gates

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/singoesdeep/kalfa/internal/config"
	"github.com/singoesdeep/kalfa/internal/types"
)

const shots = ".kalfa-shots/**/*.png"

// outputGate is a gate that runs the "write" helper with args.
func outputGate(t *testing.T, globs []string, args ...string) config.Gate {
	t.Helper()
	t.Setenv(helperEnv, "write")
	return gate(func(g *config.Gate) {
		g.Run = strings.Join(append([]string{bin()}, args...), " ")
		g.Outputs = globs
	})
}

// saver is a SaveOutput hook that records what it is given.
type saver struct {
	rels []string
	fail string
}

func (s *saver) observer(t *testing.T) *GateObserver {
	return &GateObserver{SaveOutput: func(_ config.Gate, rel, src string) (string, error) {
		if !filepath.IsAbs(src) {
			t.Errorf("src %q is not absolute", src)
		}
		if _, err := os.ReadFile(src); err != nil {
			t.Errorf("src is not readable: %v", err)
		}
		if rel == s.fail {
			return "", errors.New("disk full")
		}
		s.rels = append(s.rels, rel)
		return "saved/" + rel, nil
	}}
}

func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	file := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// Long before the gate, so that a rewrite always changes the time.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
}

func exists(dir, rel string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil
}

func wantGone(t *testing.T, dir string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if exists(dir, rel) {
			t.Errorf("%s is still in the worktree", rel)
		}
	}
}

func wantKept(t *testing.T, dir string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if !exists(dir, rel) {
			t.Errorf("%s is gone from the worktree", rel)
		}
	}
}

func wantStrings(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}

func testGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// commitTree makes dir a repository with everything in it committed.
func commitTree(t *testing.T, dir string) {
	t.Helper()
	testGit(t, dir, "init", "-q", "-b", "main")
	testGit(t, dir, "config", "core.autocrlf", "false")
	testGit(t, dir, "add", "--all", "--force")
	testGit(t, dir, "-c", "user.email=test@example.com", "-c", "user.name=Test", "-c", "commit.gpgsign=false",
		"commit", "-q", "--allow-empty", "-m", "first")
}

func linkDir(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestOutputsAreSavedAndRemoved(t *testing.T) {
	dir := tempDir(t, "kalfa-outputs-")
	g := outputGate(t, []string{shots, ".kalfa-shots/*.png"}, ".kalfa-shots/sub/b.png", ".kalfa-shots/a.png")
	s := &saver{}
	obs := s.observer(t)
	var finished types.GateResult
	obs.OnFinish = func(r types.GateResult) { finished = r }
	r := RunGate(context.Background(), g, dir, obs)
	if !r.Ok || r.ExitCode != 0 {
		t.Fatalf("result = %+v", r)
	}
	wantStrings(t, "saved", s.rels, ".kalfa-shots/a.png", ".kalfa-shots/sub/b.png")
	wantStrings(t, "Outputs", r.Outputs, "saved/.kalfa-shots/a.png", "saved/.kalfa-shots/sub/b.png")
	wantStrings(t, "SkippedOutputs", r.SkippedOutputs)
	wantStrings(t, "OnFinish's Outputs", finished.Outputs, r.Outputs...)
	wantGone(t, dir, ".kalfa-shots")
	wantKept(t, dir, ".")
}

func TestOutputsOfAFailedGate(t *testing.T) {
	t.Run("a failing command", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		g := outputGate(t, []string{shots}, "say=broken", ".kalfa-shots/a.png", "exit=3")
		s := &saver{}
		r := RunGate(context.Background(), g, dir, s.observer(t))
		if r.Ok || r.ExitCode != 3 || r.Output != "broken" {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "Outputs", r.Outputs, "saved/.kalfa-shots/a.png")
		wantGone(t, dir, ".kalfa-shots")
	})

	t.Run("a failing command that wrote nothing keeps its own failure", func(t *testing.T) {
		g := outputGate(t, []string{shots}, "say=broken", "exit=3")
		r := RunGate(context.Background(), g, tempDir(t, "kalfa-outputs-"), nil)
		if r.Ok || r.ExitCode != 3 || r.Output != "broken" {
			t.Errorf("result = %+v", r)
		}
	})

	t.Run("a timed-out command", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		g := outputGate(t, []string{shots}, ".kalfa-shots/a.png", "hang")
		g.TimeoutMs = 5000
		s := &saver{}
		r := RunGate(context.Background(), g, dir, s.observer(t))
		if r.Ok || !strings.HasPrefix(r.Output, `Gate "g" timed out after 5000ms.`) {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "Outputs", r.Outputs, "saved/.kalfa-shots/a.png")
		wantGone(t, dir, ".kalfa-shots")
	})

	t.Run("a cancelled command", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		g := outputGate(t, []string{shots}, ".kalfa-shots/a.png", "say=written", "hang")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s := &saver{}
		obs := s.observer(t)
		obs.OnOutput = func(config.Gate, string, string) { cancel() }
		r := RunGate(ctx, g, dir, obs)
		if r.Ok || !strings.HasPrefix(r.Output, `Gate "g" was aborted.`) {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "Outputs", r.Outputs, "saved/.kalfa-shots/a.png")
		wantGone(t, dir, ".kalfa-shots")
	})
}

func TestMissingOutputs(t *testing.T) {
	t.Run("fail a passing gate, in a line trimming cannot remove", func(t *testing.T) {
		g := outputGate(t, []string{shots, "out/*.webp"}, "say="+strings.Repeat("x", 200))
		g.MaxOutputChars = 10
		r := RunGate(context.Background(), g, tempDir(t, "kalfa-outputs-"), nil)
		want := "declared outputs missing: " + shots + ", out/*.webp\n[... 190 characters trimmed ...]\nxxxxxxxxxx"
		if r.Ok || r.ExitCode != 0 || r.Output != want {
			t.Errorf("result = %+v", r)
		}
	})

	t.Run("halt the gates after a required gate", func(t *testing.T) {
		g := outputGate(t, []string{shots}, "say=ok")
		results := RunGates(context.Background(), []config.Gate{g, gate(nil)}, tempDir(t, "kalfa-outputs-"), nil)
		if len(results) != 2 || results[0].Ok || results[1].Skipped == nil || !*results[1].Skipped {
			t.Errorf("results = %+v", results)
		}
	})

	t.Run("are not made up for by a stale file", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, ".kalfa-shots/old.png", "old")
		s := &saver{}
		r := RunGate(context.Background(), outputGate(t, []string{shots}, "say=ok"), dir, s.observer(t))
		if r.Ok || !strings.HasPrefix(r.Output, "declared outputs missing: "+shots+"\n") {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "saved", s.rels, ".kalfa-shots/old.png")
		wantGone(t, dir, ".kalfa-shots")
	})

	t.Run("a rewritten file of the same size counts as produced", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, ".kalfa-shots/a.png", "old")
		r := RunGate(context.Background(), outputGate(t, []string{shots}, ".kalfa-shots/a.png=3"), dir, nil)
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
	})
}

func TestOutputCaps(t *testing.T) {
	t.Run("files", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		g := outputGate(t, []string{"out/*.png"}, "out/a.png", "out/b.png", "out/c.png")
		files := 2
		g.MaxOutputFiles = &files
		r := RunGate(context.Background(), g, dir, (&saver{}).observer(t))
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "Outputs", r.Outputs, "saved/out/a.png", "saved/out/b.png")
		wantStrings(t, "SkippedOutputs", r.SkippedOutputs, "out/c.png")
		wantGone(t, dir, "out")
	})

	t.Run("bytes, where a later smaller file still fits", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		g := outputGate(t, []string{"out/*.png"}, "out/a.png=700000", "out/b.png=700000", "out/c.png=200000")
		mb := 1
		g.MaxOutputMB = &mb
		r := RunGate(context.Background(), g, dir, (&saver{}).observer(t))
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "Outputs", r.Outputs, "saved/out/a.png", "saved/out/c.png")
		wantStrings(t, "SkippedOutputs", r.SkippedOutputs, "out/b.png")
		wantGone(t, dir, "out")
	})

	t.Run("a gate whose every file is skipped passes", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		g := outputGate(t, []string{"out/*.png"}, "out/a.png=1048577")
		mb := 1
		g.MaxOutputMB = &mb
		r := RunGate(context.Background(), g, dir, (&saver{}).observer(t))
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "SkippedOutputs", r.SkippedOutputs, "out/a.png")
		wantGone(t, dir, "out")
	})
}

func TestOutputThatCannotBeSaved(t *testing.T) {
	dir := tempDir(t, "kalfa-outputs-")
	g := outputGate(t, []string{"out/*.png"}, "say=done", "out/a.png", "out/b.png")
	r := RunGate(context.Background(), g, dir, (&saver{fail: "out/a.png"}).observer(t))
	if r.Ok || r.ExitCode != 0 || r.Output != "could not save declared output out/a.png: disk full\ndone" {
		t.Errorf("result = %+v", r)
	}
	wantStrings(t, "Outputs", r.Outputs, "saved/out/b.png")
	wantKept(t, dir, "out/a.png")
	wantGone(t, dir, "out/b.png")
}

func TestOutputsWithoutAHook(t *testing.T) {
	dir := tempDir(t, "kalfa-outputs-")
	r := RunGate(context.Background(), outputGate(t, []string{shots}, ".kalfa-shots/a.png"), dir, nil)
	if !r.Ok || r.Outputs != nil || r.SkippedOutputs != nil {
		t.Errorf("result = %+v", r)
	}
	wantGone(t, dir, ".kalfa-shots")
	r = RunGate(context.Background(), outputGate(t, []string{shots}, "say=ok"), dir, nil)
	if r.Ok || !strings.HasPrefix(r.Output, "declared outputs missing: ") {
		t.Errorf("result = %+v", r)
	}
}

func TestCommittedOutputs(t *testing.T) {
	t.Run("only what HEAD has is kept, whatever the index says", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, "img/changed.png", "old")
		put(t, dir, "img/same.png", "old")
		commitTree(t, dir)
		put(t, dir, "img/staged.png", "old")
		testGit(t, dir, "add", "--all", "--force")
		s := &saver{}
		r := RunGate(context.Background(), outputGate(t, []string{"img/*.png"}, "img/changed.png=9"), dir, s.observer(t))
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "saved", s.rels, "img/changed.png", "img/staged.png")
		wantKept(t, dir, "img/changed.png", "img/same.png")
		wantGone(t, dir, "img/staged.png")
	})

	t.Run("an unchanged committed file is not an output", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, "img/same.png", "old")
		commitTree(t, dir)
		s := &saver{}
		r := RunGate(context.Background(), outputGate(t, []string{"img/*.png"}, "say=ok"), dir, s.observer(t))
		if r.Ok || !strings.HasPrefix(r.Output, "declared outputs missing: ") {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "saved", s.rels)
		wantKept(t, dir, "img/same.png")
	})

	t.Run("a glob in another case still finds the committed file", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, "Img/Same.png", "old")
		commitTree(t, dir)
		RunGate(context.Background(), outputGate(t, []string{"img/*.PNG", "img/same.png"}, "say=ok"), dir, nil)
		wantKept(t, dir, "Img/Same.png")
	})

	t.Run("a committed file renamed only in case is kept", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, "img/a.png", "old")
		commitTree(t, dir)
		if !exists(dir, "IMG/A.png") {
			t.Skip("the disk is case-sensitive")
		}
		if err := os.Rename(filepath.Join(dir, "img", "a.png"), filepath.Join(dir, "img", "A.png")); err != nil {
			t.Fatal(err)
		}
		RunGate(context.Background(), outputGate(t, []string{"img/*.png"}, "say=ok"), dir, nil)
		wantKept(t, dir, "img/a.png")
	})

	t.Run("nothing is removed when git cannot list HEAD", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, ".git", "gitdir: nowhere")
		r := RunGate(context.Background(), outputGate(t, []string{"out/*.png"}, "out/a.png"), dir, nil)
		if r.Ok || !strings.HasPrefix(r.Output, "declared outputs were left in the worktree: git ls-tree") {
			t.Errorf("result = %+v", r)
		}
		wantKept(t, dir, "out/a.png")
	})
}

func TestOutputsNeverReach(t *testing.T) {
	t.Run("the repository and Kalfa's state", func(t *testing.T) {
		dir := tempDir(t, "kalfa-outputs-")
		commitTree(t, dir)
		put(t, dir, ".git/x.png", "x")
		put(t, dir, ".kalfa/x.png", "x")
		s := &saver{}
		g := outputGate(t, []string{"**/*.png", ".git/*.png", ".kalfa/x.png"}, "a.png", ".kalfa/new.png")
		r := RunGate(context.Background(), g, dir, s.observer(t))
		if !r.Ok {
			t.Errorf("result = %+v", r)
		}
		wantStrings(t, "saved", s.rels, "a.png")
		wantKept(t, dir, ".git/x.png", ".kalfa/x.png", ".kalfa/new.png")
	})

	t.Run("the .git file of a linked worktree", func(t *testing.T) {
		repo, dir := tempDir(t, "kalfa-outputs-"), filepath.Join(tempDir(t, "kalfa-outputs-"), "wt")
		commitTree(t, repo)
		testGit(t, repo, "worktree", "add", "-q", dir)
		s := &saver{}
		RunGate(context.Background(), outputGate(t, []string{"**", ".git"}, "a.png"), dir, s.observer(t))
		wantStrings(t, "saved", s.rels, "a.png")
		wantKept(t, dir, ".git")
	})

	t.Run("anything through a link", func(t *testing.T) {
		dir, outside := tempDir(t, "kalfa-outputs-"), tempDir(t, "kalfa-outputs-")
		put(t, outside, "x.png", "x")
		put(t, dir, "out/real.txt", "x")
		linkDir(t, outside, filepath.Join(dir, "linked"))
		linkDir(t, outside, filepath.Join(dir, "out", "linked"))
		s := &saver{}
		g := outputGate(t, []string{"**/*.png", "linked/*.png", "out/linked/x.png"}, "out/a.png")
		RunGate(context.Background(), g, dir, s.observer(t))
		wantStrings(t, "saved", s.rels, "out/a.png")
		wantKept(t, outside, "x.png")
		wantKept(t, dir, "linked", "out/linked", "out/real.txt")
	})
}

func TestOutputsInAWorktreeReachedThroughALink(t *testing.T) {
	dir := tempDir(t, "kalfa-outputs-")
	link := filepath.Join(tempDir(t, "kalfa-outputs-"), "wt")
	linkDir(t, dir, link)
	s := &saver{}
	r := RunGate(context.Background(), outputGate(t, []string{"*.png"}, "a.png"), link, s.observer(t))
	if !r.Ok {
		t.Errorf("result = %+v", r)
	}
	wantStrings(t, "saved", s.rels, "a.png")
	wantGone(t, dir, "a.png")
}

func TestOutputGlobs(t *testing.T) {
	dir := tempDir(t, "kalfa-outputs-")
	for _, rel := range []string{"a.png", "out/b.png", "out/deep/c.png", "out/d.txt"} {
		put(t, dir, rel, "x")
	}
	for glob, want := range map[string][]string{
		"*.png":            {"a.png"},
		"**/*.png":         {"a.png", "out/b.png", "out/deep/c.png"},
		"out/*.png":        {"out/b.png"},
		"./out//*.png":     {"out/b.png"},
		"out/**":           {"out/b.png", "out/d.txt", "out/deep/c.png"},
		"*/deep/c.png":     {"out/deep/c.png"},
		"out/deep/c.png":   {"out/deep/c.png"},
		"OUT/B.PNG":        {"out/b.png"},
		"out":              nil,
		"absent/**/*.png":  nil,
		"out/b.png/*":      nil,
		"../**/*.png":      nil,
		"out/deep/?.png":   {"out/deep/c.png"},
		"out/deep/*/x.png": nil,
	} {
		found := matchOutputs(dir, []string{glob})
		for _, rel := range want {
			if _, ok := found[rel]; !ok {
				t.Errorf("%s does not match %s", glob, rel)
			}
		}
		if len(found) != len(want) {
			t.Errorf("%s matches %v, want %q", glob, found, want)
		}
	}
}

func TestOnlyAGateWithOutputsStartsGit(t *testing.T) {
	dir := tempDir(t, "kalfa-outputs-")
	commitTree(t, dir)
	trace := filepath.Join(tempDir(t, "kalfa-outputs-"), "trace")
	// git itself writes this file whenever it starts.
	t.Setenv("GIT_TRACE", trace)
	g := outputGate(t, nil, "a.png")
	if r := RunGate(context.Background(), g, dir, nil); !r.Ok || r.Outputs != nil {
		t.Errorf("result = %+v", r)
	}
	wantKept(t, dir, "a.png")
	if _, err := os.Stat(trace); err == nil {
		t.Error("a gate without outputs started git")
	}
	g.Outputs = []string{"*.png"}
	RunGate(context.Background(), g, dir, nil)
	if _, err := os.Stat(trace); err != nil {
		t.Errorf("the trace does not see git: %v", err)
	}
}

func TestDeclaringImages(t *testing.T) {
	named := func(name string, globs ...string) config.Gate {
		return gate(func(g *config.Gate) { g.Name, g.Outputs = name, globs })
	}
	var got []string
	for _, g := range DeclaringImages([]config.Gate{
		named("none"), named("dist", "dist/**"), named("shots", shots), named("mixed", "dist/**", "out/*.WEBP"), named("text", "out/*.txt"),
	}) {
		got = append(got, g.Name)
	}
	wantStrings(t, "gates", got, "shots", "mixed")
}

func TestRemoveLeftOutputs(t *testing.T) {
	list := []config.Gate{
		gate(func(g *config.Gate) { g.Outputs = []string{"shots/**/*.png"} }),
		gate(func(g *config.Gate) { g.Outputs = []string{"web/*.png", ".kalfa/*.png"} }),
	}
	tree := func(t *testing.T) string {
		dir := tempDir(t, "kalfa-outputs-")
		put(t, dir, "shots/base/committed.png", "x")
		commitTree(t, dir)
		for _, rel := range []string{"shots/a.png", "shots/new/deep/b.png", "shots/new/note.txt", "shots/only/c.png",
			"web/own.png", ".kalfa/state.png", "other.png"} {
			put(t, dir, rel, "x")
		}
		return dir
	}

	t.Run("keeps HEAD's files and the excluded path", func(t *testing.T) {
		dir := tree(t)
		put(t, dir, "shots/base/committed.png", "changed")
		// Kalfa stages everything at times; the index protects nothing.
		testGit(t, dir, "add", "--all", "--force")
		RemoveLeftOutputs(dir, list, func(rel string) bool { return strings.HasPrefix(rel, "web/") })
		wantGone(t, dir, "shots/a.png", "shots/new/deep", "shots/only")
		wantKept(t, dir, "shots/base/committed.png", "shots/new/note.txt", "web/own.png", ".kalfa/state.png", "other.png")
	})
	t.Run("without an excluded path", func(t *testing.T) {
		dir := tree(t)
		RemoveLeftOutputs(dir, list, nil)
		wantGone(t, dir, "shots/a.png", "web")
		wantKept(t, dir, "shots/base/committed.png")
	})
	t.Run("deletes nothing when HEAD cannot be read", func(t *testing.T) {
		dir := tree(t)
		if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		RemoveLeftOutputs(dir, list, nil)
		wantKept(t, dir, "shots/a.png", "web/own.png")
	})
	t.Run("does not follow a link", func(t *testing.T) {
		dir, outside := tree(t), tempDir(t, "kalfa-outside-")
		put(t, outside, "theirs.png", "x")
		linkDir(t, outside, filepath.Join(dir, "shots", "link"))
		RemoveLeftOutputs(dir, list, nil)
		wantKept(t, outside, "theirs.png")
	})
}
