package main

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"fyne.io/fyne/v2/dialog"

	"github.com/katachinosekai/quill/internal/artifactreview"
)

func reviewArtifactStorage() (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("isolated artifact review requires Linux")
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(config, appID, "artifact-review")
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("the artifact review profile requires a private configuration directory")
	}
	return filepath.EvalSymlinks(path)
}

func openReviewArtifactProfile(root string) (artifactreview.Workspace, error) {
	storage, err := reviewArtifactStorage()
	if err != nil {
		return artifactreview.Workspace{}, err
	}
	if filepath.Dir(root) != storage || !strings.HasPrefix(filepath.Base(root), "workspace-") {
		return artifactreview.Workspace{}, errors.New("review profile is outside Quill's private configuration area")
	}
	return artifactreview.Open(root)
}

func reviewArtifactSignIn(args []string) error {
	if len(args) != 1 {
		return errors.New("open the artifact review panel to sign in to its dedicated profile")
	}
	profile, err := openReviewArtifactProfile(args[0])
	if err != nil {
		return err
	}
	provider, err := reviewArtifactProvider("")
	if err != nil {
		return err
	}
	staged, cleanup, err := stageReviewArtifactProvider(provider, reviewArtifactRuntimeID(provider))
	if err != nil {
		return err
	}
	defer cleanup()
	workspace, err := artifactreview.New(filepath.Dir(profile.Root))
	if err != nil {
		return err
	}
	defer os.RemoveAll(workspace.Root)
	bin, argv, err := workspace.Launch(staged, []string{"-c", "cli_auth_credentials_store=\"file\"", "login", "--device-auth"})
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, argv...)
	cmd.Dir, cmd.Env = workspace.Checkout, artifactreview.LauncherEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	login, err := readReviewArtifactLogin(workspace.State)
	if err != nil {
		return err
	}
	return saveReviewArtifactLogin(profile.State, login.auth)
}

func saveReviewArtifactLogin(state string, auth []byte) error {
	root, err := os.OpenRoot(state)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(".codex", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := root.Lstat(".codex")
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return errors.New("the review credential directory is not private")
	}
	dir, err := root.OpenRoot(".codex")
	if err != nil {
		return err
	}
	defer dir.Close()
	current, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return errors.New("the review credential directory changed")
	}
	name := ".auth-" + rand.Text()
	file, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer dir.Remove(name)
	_, writeErr := file.Write(auth)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return dir.Rename(name, "auth.json")
}

func (v *reviewArtifactView) openReviewArtifactSignIn(profile string) {
	self, err := os.Executable()
	if err != nil {
		dialog.ShowError(err, v.window)
		return
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }
	command := quote(self) + " artifact-review-sign-in " + quote(profile)
	cmd, err := openTerminal("Sign in to isolated ChatGPT", command)
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		dialog.ShowError(err, v.window)
		return
	}
	go func() { _ = cmd.Wait() }()
}
