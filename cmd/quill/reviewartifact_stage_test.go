//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/katachinosekai/quill/internal/artifactreview"
)

func TestReviewArtifactStagePinsBytes(t *testing.T) {
	source := filepath.Join(t.TempDir(), "codex")
	contents := []byte("\x7fELFfixture")
	if err := os.WriteFile(source, contents, 0o700); err != nil {
		t.Fatal(err)
	}
	digest := reviewArtifactDigest(contents)
	if _, cleanup, err := stageReviewArtifactProvider(source, digest+"changed"); err == nil {
		cleanup()
		t.Fatal("the stage accepted bytes outside the pinned digest")
	}
	staged, cleanup, err := stageReviewArtifactProvider(source, digest)
	if err != nil {
		t.Skipf("no executable temp filesystem: %v", err)
	}
	defer cleanup()
	data, err := os.ReadFile(staged)
	if err != nil || string(data) != string(contents) {
		t.Fatalf("stage bytes differ: %q, %v", data, err)
	}
}

func TestReviewArtifactDedicatedProfileDoesNotFollowCredentialLinks(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	storage, err := reviewArtifactStorage()
	if err != nil {
		t.Fatal(err)
	}
	profile, err := artifactreview.New(storage)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	const auth = `{"auth_mode":"chatgpt","tokens":{"account_id":"fixture","access_token":"synthetic"}}`
	if err := os.WriteFile(filepath.Join(outside, "auth.json"), []byte(auth), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(profile.State, ".codex")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := openReviewArtifactLogin(profile.Root); err == nil {
		t.Fatal("review loaded credentials through a symlink")
	}
	if err := saveReviewArtifactLogin(profile.State, []byte(auth)); err == nil {
		t.Fatal("sign-in wrote credentials through a symlink")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := saveReviewArtifactLogin(profile.State, []byte(auth)); err != nil {
		t.Fatal(err)
	}
	login, err := openReviewArtifactLogin(profile.Root)
	if err != nil || login.account != reviewArtifactDigest([]byte("fixture")) {
		t.Fatalf("could not load the dedicated synthetic profile: %v", err)
	}
}
