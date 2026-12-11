package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func wantTreePathError(t *testing.T, root, file, kind, want string) {
	t.Helper()
	got, err := CheckedTreePath(root, file, kind)
	if err == nil {
		t.Fatalf("CheckedTreePath(%q) = %q, want error %q", file, got, want)
	}
	if err.Error() != want {
		t.Fatalf("CheckedTreePath(%q) error = %q, want %q", file, err.Error(), want)
	}
}

func TestCheckedTreePath(t *testing.T) {
	t.Parallel()
	t.Run("refuses a path outside the root", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		wantTreePathError(t, root, filepath.Join("..", "x.txt"), "file",
			"generated path is outside the worktree: "+filepath.Join("..", "x.txt"))
		wantTreePathError(t, root, filepath.Join("a", "..", "..", "x.txt"), "file",
			"generated path is outside the worktree: "+filepath.Join("a", "..", "..", "x.txt"))
		outside := filepath.Join(filepath.Dir(root), "elsewhere.txt")
		wantTreePathError(t, root, outside, "file", "generated path is outside the worktree: "+outside)
	})

	t.Run("refuses a rooted path without a drive on Windows", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS != "windows" {
			t.Skip("a path without a drive is only rooted-but-relative on Windows")
		}
		root := t.TempDir()
		wantTreePathError(t, root, "/x.txt", "file", "generated path is outside the worktree: /x.txt")
		wantTreePathError(t, root, `\x.txt`, "file", `generated path is outside the worktree: \x.txt`)
		vol := filepath.VolumeName(root)
		got, err := CheckedTreePath(root, vol+"x.txt", "file")
		if err != nil || got != filepath.Join(root, "x.txt") {
			t.Fatalf("CheckedTreePath(%q) = %q, %v", vol+"x.txt", got, err)
		}
	})

	t.Run("refuses .. and the root itself", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		wantTreePathError(t, root, "..", "file", "generated path is outside the worktree: ..")
		wantTreePathError(t, root, ".", "directory", "generated path is outside the worktree: .")
		wantTreePathError(t, root, "", "file", "generated path is outside the worktree: ")
	})

	t.Run("refuses a symbolic link", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		target := t.TempDir()
		if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
			t.Skipf("cannot create symbolic links here: %v", err)
		}
		rel := filepath.Join("link", "a.txt")
		wantTreePathError(t, root, rel, "file", "generated path contains a symbolic link: "+rel)
	})

	t.Run("refuses a junction on Windows", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS != "windows" {
			t.Skip("junctions are a Windows feature")
		}
		root := t.TempDir()
		target := t.TempDir()
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "junction"), target).CombinedOutput(); err != nil {
			t.Skipf("cannot create a junction here: %v %s", err, out)
		}
		rel := filepath.Join("junction", "a.txt")
		wantTreePathError(t, root, rel, "file", "generated path contains a symbolic link: "+rel)
	})

	t.Run("refuses a hard-linked file", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "a.txt"), "a\n")
		if err := os.Link(filepath.Join(root, "a.txt"), filepath.Join(root, "b.txt")); err != nil {
			t.Skipf("cannot create hard links here: %v", err)
		}
		wantTreePathError(t, root, "a.txt", "file", "generated path is not a regular file with one link: a.txt")
	})

	t.Run("refuses a file where a directory is needed, and a directory where a file is", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "f"), "f\n")
		if err := os.Mkdir(filepath.Join(root, "d"), 0o755); err != nil {
			t.Fatal(err)
		}
		rel := filepath.Join("f", "x.txt")
		wantTreePathError(t, root, rel, "file", "generated path is not a directory: "+rel)
		wantTreePathError(t, root, "f", "directory", "generated path is not a directory: f")
		wantTreePathError(t, root, "d", "file", "generated path is not a regular file with one link: d")
	})

	t.Run("accepts a valid nested path", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := CheckedTreePath(root, filepath.Join("a", "b", "new", "c.txt"), "file")
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(root, "a", "b", "new", "c.txt"); got != want {
			t.Fatalf("CheckedTreePath = %q, want %q", got, want)
		}
		writeFile(t, filepath.Join(root, "a", "b", "c.txt"), "c\n")
		if got, err := CheckedTreePath(root, "a/b/c.txt", ""); err != nil || got != filepath.Join(root, "a", "b", "c.txt") {
			t.Fatalf("CheckedTreePath(existing file) = %q, %v", got, err)
		}
		if got, err := CheckedTreePath(root, filepath.Join("a", "b"), "directory"); err != nil || got != filepath.Join(root, "a", "b") {
			t.Fatalf("CheckedTreePath(directory) = %q, %v", got, err)
		}
	})
}
