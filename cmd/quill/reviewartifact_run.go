package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/katachinosekai/quill/internal/artifactreview"
)

const (
	reviewArtifactProfilePref = "artifactReviewProfile"
	reviewArtifactScopePref   = "artifactReviewScopes"
)

type reviewArtifactLogin struct {
	auth    []byte
	account string
}

func openReviewArtifactLogin(profile string) (reviewArtifactLogin, error) {
	failure := errors.New("sign in to the dedicated ChatGPT review account first")
	w, err := openReviewArtifactProfile(profile)
	if err != nil {
		return reviewArtifactLogin{}, failure
	}
	return readReviewArtifactLogin(w.State)
}

func readReviewArtifactLogin(state string) (reviewArtifactLogin, error) {
	failure := errors.New("sign in to the dedicated ChatGPT review account first")
	root, err := os.Open(state)
	if err != nil {
		return reviewArtifactLogin{}, failure
	}
	defer root.Close()
	file, err := openReviewArtifactFile(root, ".codex/auth.json")
	if err != nil {
		return reviewArtifactLogin{}, failure
	}
	defer file.Close()
	auth, err := io.ReadAll(io.LimitReader(file, 128<<10))
	var data struct {
		AuthMode string `json:"auth_mode"`
		Tokens   struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err != nil || json.Unmarshal(auth, &data) != nil || data.AuthMode != "chatgpt" || data.Tokens.AccountID == "" || data.Tokens.AccessToken == "" {
		return reviewArtifactLogin{}, failure
	}
	return reviewArtifactLogin{auth: auth, account: reviewArtifactDigest([]byte(data.Tokens.AccountID))}, nil
}

func reviewArtifactProvider(workspace string) (string, error) {
	for _, path := range []string{"/etc/codex/config.toml", "/etc/codex/requirements.toml", "/etc/codex/managed_config.toml"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return "", errors.New("isolated artifact review is unavailable while system Codex policy is installed")
		}
	}
	bin, err := codexBinary()
	if err != nil {
		return "", err
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return "", err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return "", err
	}
	// The standard sandbox exposes these read-only system paths. Refuse a
	// source workspace that could be visible through a system mount.
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	for _, system := range []string{"/usr", "/etc/pki", "/etc/ssl", "/etc/ld.so.cache", "/etc/alternatives"} {
		if workspace != "" && (reviewArtifactWithin(system, workspace) || reviewArtifactWithin(workspace, system)) {
			return "", errors.New("the source workspace overlaps the review sandbox's system mounts")
		}
		if reviewArtifactWithin(system, home) || reviewArtifactWithin(home, system) {
			return "", errors.New("the host home overlaps the review sandbox's system mounts")
		}
	}
	if workspace != "" && reviewArtifactWithin(workspace, bin) {
		return "", errors.New("the configured Codex executable is inside the source workspace")
	}
	return bin, nil
}

func reviewArtifactArgs() []string {
	return []string{
		"--ask-for-approval", "never", "-c", `web_search="disabled"`,
		"exec", "--json", "--ephemeral", "--skip-git-repo-check",
		"--ignore-user-config", "--ignore-rules", "--sandbox", "read-only", "--no-subagents",
		"--disable", "shell_tool", "--disable", "unified_exec", "--disable", "request_permissions_tool",
		"--disable", "apps", "--disable", "plugins", "--disable", "remote_plugin",
		"--disable", "multi_agent", "--disable", "multi_agent_v2",
		"--disable", "goals", "--disable", "hooks", "--disable", "memories", "--disable", "external_agent_memory_import",
		"--disable", "browser_use", "--disable", "browser_use_external", "--disable", "in_app_browser",
		"-",
	}
}

func runReviewArtifact(ctx context.Context, bundle reviewArtifactBundle, granted, current reviewArtifactScope, profile string) (string, error) {
	if err := verifyReviewArtifactGrant(bundle, granted, current); err != nil {
		return "", err
	}
	login, err := openReviewArtifactLogin(profile)
	if err != nil {
		return "", err
	}
	provider, err := reviewArtifactProvider(current.Workspace)
	if err != nil {
		return "", err
	}
	if login.account != granted.Account || reviewArtifactRuntimeID(provider) != granted.Runtime {
		return "", errors.New("the signed-in account or Codex runtime changed; preview and approve a new grant")
	}
	storage, err := reviewArtifactStorage()
	if err != nil {
		return "", err
	}
	workspace, err := artifactreview.New(storage)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(workspace.Root)
	codexHome := filepath.Join(workspace.State, ".codex")
	if err := os.Mkdir(codexHome, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), login.auth, 0o600); err != nil {
		return "", err
	}
	staged, cleanup, err := stageReviewArtifactProvider(provider, granted.Runtime)
	if err != nil {
		return "", err
	}
	defer cleanup()
	bin, args, err := workspace.Launch(staged, reviewArtifactArgs())
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = workspace.Checkout, artifactreview.LauncherEnv(), strings.NewReader(bundle.payload)
	cmd.WaitDelay = 2 * time.Second
	out := &reviewOutput{limit: 4 << 20}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil || out.truncated {
		return "", errors.New("ChatGPT did not complete the isolated review. Delivery may already have occurred. Quill stopped the attempt without retrying.")
	}
	return reviewArtifactReply(out.buffer.String())
}

func reviewArtifactRuntimeID(path string) string {
	f, err := openReviewArtifactExecutable(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() > 512<<20 {
		return ""
	}
	hash := sha256.New()
	n, readErr := io.Copy(hash, io.LimitReader(f, before.Size()+1))
	after, statErr := os.Stat(path)
	if readErr != nil || statErr != nil || n != before.Size() || !os.SameFile(before, after) ||
		after.Size() != before.Size() || after.ModTime() != before.ModTime() {
		return ""
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func verifyReviewArtifactGrant(bundle reviewArtifactBundle, granted, current reviewArtifactScope) error {
	if granted != current || granted.SourceSession == "" || granted.Workspace == "" || granted.Recipient != reviewArtifactRecipient ||
		granted.Account == "" || granted.Runtime == "" || granted.Bundle == "" || granted.Bundle != bundle.digest ||
		bundle.digest != reviewArtifactDigest([]byte(bundle.payload)) {
		return errors.New("there is no matching grant for this artifact and recipient")
	}
	return nil
}

func reviewArtifactReply(events string) (string, error) {
	var reply []string
	completed := false
	for line := range strings.SplitSeq(events, "\n") {
		var event struct {
			Type string
			Item struct{ Type, Text string }
		}
		if json.Unmarshal([]byte(line), &event) != nil {
			continue
		}
		switch event.Type {
		case "error", "turn.failed":
			return "", errors.New("ChatGPT reported a failed review. Quill stopped the attempt without retrying.")
		case "turn.completed":
			completed = true
		case "item.completed":
			if event.Item.Type == "agent_message" && event.Item.Text != "" {
				reply = append(reply, event.Item.Text)
			}
		}
	}
	if !completed || len(reply) == 0 {
		return "", errors.New("ChatGPT returned no review. Quill stopped the attempt without retrying.")
	}
	return strings.Join(reply, "\n\n"), nil
}
