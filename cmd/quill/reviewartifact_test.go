package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestReviewArtifactRuntimeIDTracksBytes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("isolated review requires Linux")
	}
	path := filepath.Join(t.TempDir(), "fixture-runtime")
	stamp := time.Unix(1600000000, 0)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write("runtime-one")
	first := reviewArtifactRuntimeID(path)
	write("runtime-two")
	if second := reviewArtifactRuntimeID(path); first == "" || second == "" || second == first {
		t.Fatalf("runtime identity did not follow the executable bytes: %q versus %q", first, second)
	}
}

func TestReviewArtifactCapture(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("isolated review requires Linux")
	}
	workspace := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(workspace, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("file", "selected source\n")
	write("sensitive", "unselected secret")
	bundle, err := captureReviewArtifact(workspace, "file", "chosen patch", "test passed", "Check the change", "")
	if err != nil {
		t.Fatal(err)
	}
	write("file", "changed after preview")
	for _, want := range []string{"selected source", "chosen patch", "test passed", reviewArtifactDigest([]byte("selected source\n"))} {
		if !strings.Contains(bundle.payload, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, forbidden := range []string{"unselected secret", "changed after preview", workspace} {
		if strings.Contains(bundle.payload, forbidden) {
			t.Errorf("payload includes %q", forbidden)
		}
	}
	if bundle.digest != reviewArtifactDigest([]byte(bundle.payload)) {
		t.Fatal("the digest does not cover the exact outbound content")
	}
}

func TestReviewArtifactRejectsUnsafeSelection(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("isolated review requires Linux")
	}
	workspace, outside := t.TempDir(), t.TempDir()
	for _, path := range []string{filepath.Join(outside, "private"), filepath.Join(workspace, "real")} {
		if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"link": filepath.Join(outside, "private"), "directory": outside, "inner": "real"} {
		if err := os.Symlink(target, filepath.Join(workspace, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(workspace, "real"), filepath.Join(workspace, "hard")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"..", "../private", filepath.Join(outside, "private"), "link", "directory/private", "inner", "hard", "real", ".git/config", "private/.git/index"} {
		if _, err := captureReviewArtifact(workspace, name, "", "", "Review", ""); err == nil {
			t.Errorf("accepted unsafe file %q", name)
		}
	}
	if _, err := captureReviewArtifact(workspace, "", "A\x00B", "", "Review", ""); err == nil {
		t.Error("accepted binary patch")
	}
	if _, err := captureReviewArtifact(workspace, "", strings.Repeat("X", reviewArtifactLimit), "", "Review", ""); err == nil {
		t.Error("accepted oversized bundle")
	}
}

func TestReviewArtifactExactGrant(t *testing.T) {
	bundle := reviewArtifactBundle{payload: "text", digest: reviewArtifactDigest([]byte("text"))}
	granted := reviewArtifactScope{"source", "/project", reviewArtifactRecipient, "account", "runtime", bundle.digest}
	if err := verifyReviewArtifactGrant(bundle, granted, granted); err != nil {
		t.Fatal(err)
	}
	for field, update := range map[string]func(*reviewArtifactScope){
		"session":    func(s *reviewArtifactScope) { s.SourceSession = "other" },
		"workspace":  func(s *reviewArtifactScope) { s.Workspace = "/other" },
		"provider":   func(s *reviewArtifactScope) { s.Recipient = "other" },
		"account":    func(s *reviewArtifactScope) { s.Account = "other" },
		"runtime":    func(s *reviewArtifactScope) { s.Runtime = "other" },
		"artifact":   func(s *reviewArtifactScope) { s.Bundle = "other" },
		"revocation": func(s *reviewArtifactScope) { *s = reviewArtifactScope{} },
	} {
		changed := granted
		update(&changed)
		if err := verifyReviewArtifactGrant(bundle, granted, changed); err == nil {
			t.Errorf("grant authorized a change of %s", field)
		}
	}
	bundle.payload = "unapproved"
	if err := verifyReviewArtifactGrant(bundle, granted, granted); err == nil {
		t.Fatal("grant authorized altered payload bytes")
	}
}

func TestReviewArtifactTerminalResult(t *testing.T) {
	const reply = `{"type":"item.completed","item":{"type":"agent_message","text":"Finding"}}`
	for _, events := range []string{"", reply, reply + "\n" + `{"type":"turn.failed"}`, `{"type":"turn.completed"}`} {
		if text, err := reviewArtifactReply(events); err == nil || text != "" {
			t.Errorf("exposed a partial or failed review: %q", text)
		}
	}
	if text, err := reviewArtifactReply(reply + "\n" + `{"type":"turn.completed"}`); err != nil || text != "Finding" {
		t.Fatalf("completed review: %q, %v", text, err)
	}
}
