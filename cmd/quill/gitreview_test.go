package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitReviewRejectsReplacedWorkspace(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if out, err := exec.Command("git", "init", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	workspace := filepath.Join(root, "project")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "draft"), []byte("original draft"), 0600); err != nil {
		t.Fatal(err)
	}
	repo, bases, err := openReviewRepo(ctx, workspace)
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := repo.files(ctx, bases[0])
	if err != nil || len(files) != 1 || !files[0].untracked {
		t.Fatalf("expected the original untracked file, got %+v (%v)", files, err)
	}
	if err := os.Rename(workspace, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "draft"), []byte("different draft"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, workspace); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if patch, err := repo.patch(ctx, bases[0], files[0]); !errors.Is(err, errReviewWorkspaceChanged) || patch != "" {
			t.Fatalf("expected the stale preview to be rejected, got %q (%v)", patch, err)
		}
		if _, _, err := repo.files(ctx, bases[0]); !errors.Is(err, errReviewWorkspaceChanged) {
			t.Fatalf("expected the stale file list to be rejected, got %v", err)
		}
	}
	check()
	if err := os.Remove(workspace); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestGitReviewWorkspaceLayers(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", root, "-c", "user.email=quill@example.com", "-c", "user.name=Quill"}, args...)...)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	git("init", "--initial-branch=trunk")
	write("project/a", "first\n")
	write("project/.gitattributes", "a filter=external diff=external\n")
	write("outside", "outside\n")
	git("add", ".")
	git("commit", "-m", "initial")
	git("branch", "old")
	write("project/a", "second\n")
	git("add", ".")
	git("commit", "-m", "main")
	write("project/a", "staged\n")
	git("add", ".")
	write("project/a", "working\n")
	write("outside", "excluded\n")
	write("project/new\tfile", "untracked\n")
	write("project/binary", "\x00\xff")
	if err := os.Symlink(filepath.Join(root, "outside"), filepath.Join(root, "project/link")); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "executed")
	git("config", "filter.external.clean", "touch "+marker)
	git("config", "diff.external.command", "touch "+marker)
	ctx := context.Background()
	repo, bases, err := openReviewRepo(ctx, filepath.Join(root, "project"))
	if err != nil || len(bases) != 3 || bases[0].label != "HEAD" || bases[1].label != "Branch · old" {
		t.Fatalf("bases: %+v, %v", bases, err)
	}
	files, cut, err := repo.files(ctx, bases[1])
	if err != nil || cut || len(files) != 4 {
		t.Fatalf("files: %+v, cut=%v, err=%v", files, cut, err)
	}
	if files[0].staged != "M" || files[0].working != "M" {
		t.Fatalf("file layers: %+v", files[0])
	}
	expectations := [][]string{
		{"-first", "+staged", "-staged", "+working"},
		{"Binary file."},
		{"No text preview"},
		{"untracked"},
	}
	for i, file := range files {
		patch, err := repo.patch(ctx, bases[1], file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range expectations[i] {
			if !strings.Contains(patch, want) || strings.Contains(patch, "excluded") {
				t.Fatalf("patch for %q does not contain %q safely: %s", file.path, want, patch)
			}
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("configured Git helper executed: %v", err)
	}
	if _, err := repo.patch(ctx, bases[0], reviewFile{path: "../outside", untracked: true}); err == nil {
		t.Fatal("review accepted an escaped path")
	}
}

func TestGitReviewHunksIdentifyLayer(t *testing.T) {
	patch := "HEAD → index\n@@ -1 +1 @@\nUnstaged · index → working tree\n@@ -1 +1 @@\nUntracked · working tree\n@@ fake @@\n"
	if got := strings.Join(reviewHunks(patch), "\n"); got != "Index · -1 +1\nWorktree · -1 +1" {
		t.Fatalf("hunks: %s", got)
	}
}
