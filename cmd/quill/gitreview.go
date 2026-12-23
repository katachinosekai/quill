package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	reviewListLimit = 1 << 20
	reviewDiffLimit = 400 << 10
	reviewTimeLimit = 10 * time.Second
)

type reviewBase struct {
	label, oid string
}

type reviewFile struct {
	path, staged, working string
	untracked             bool
}

type reviewRepo struct {
	root, scope, index, objects, format, metadata string
	rootInfo, scopeInfo                           os.FileInfo
}

type reviewOutput struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (out *reviewOutput) Write(p []byte) (int, error) {
	n := min(len(p), out.limit-out.buffer.Len())
	out.truncated = out.truncated || n < len(p)
	_, _ = out.buffer.Write(p[:n])
	return len(p), nil
}

func reviewGit(ctx context.Context, dir string, env []string, limit int, args ...string) (string, bool, error) {
	flags := []string{"--no-pager", "--no-replace-objects", "--literal-pathspecs",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "core.attributesFile=/dev/null", "-c", "submodule.recurse=false",
		"-c", "maintenance.auto=false", "-c", "gc.auto=0"}
	cmd := exec.CommandContext(ctx, "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=",
		"GIT_PAGER=cat", "GIT_ATTR_NOSYSTEM=1"}, env...)
	stdout, stderr := &reviewOutput{limit: limit}, &reviewOutput{limit: 2048}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		return "", false, fmt.Errorf("Git %s: %w (%s)", args[0], err, strings.TrimSpace(stderr.buffer.String()))
	}
	return stdout.buffer.String(), stdout.truncated, nil
}

var reviewObjectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func openReviewRepo(ctx context.Context, cwd string) (reviewRepo, []reviewBase, error) {
	var repo reviewRepo
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil || !filepath.IsAbs(dir) {
		return repo, nil, errors.New("the session workspace is unavailable")
	}
	repo.scopeInfo, err = os.Stat(dir)
	if err != nil {
		return repo, nil, errors.New("the session workspace is unavailable")
	}
	read := func(args ...string) (string, error) {
		out, truncated, err := reviewGit(ctx, dir, nil, reviewListLimit, args...)
		if truncated {
			return "", errors.New("the Git repository returned too many results")
		}
		return strings.TrimSuffix(out, "\n"), err
	}
	root, err := read("rev-parse", "--show-toplevel")
	if err != nil {
		return repo, nil, err
	}
	repo.root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return repo, nil, err
	}
	repo.scope, err = filepath.Rel(repo.root, dir)
	if err != nil || repo.scope == ".." || strings.HasPrefix(repo.scope, ".."+string(os.PathSeparator)) {
		return repo, nil, errors.New("the session workspace is outside the discovered worktree")
	}
	repo.rootInfo, err = os.Stat(repo.root)
	if err != nil {
		return repo, nil, errors.New("the Git worktree is unavailable")
	}
	repo.index, err = read("rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return repo, nil, err
	}
	repo.objects, err = read("rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return repo, nil, err
	}
	repo.format, err = read("rev-parse", "--show-object-format")
	if err != nil || repo.format != "sha1" && repo.format != "sha256" {
		return repo, nil, errors.New("the Git object format is unsupported")
	}
	base := reviewBase{label: "HEAD"}
	oid, err := read("rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err == nil && reviewObjectID.MatchString(oid) {
		base.oid = oid
	} else {
		base.label = "Empty history"
	}
	bases := []reviewBase{base}
	refs, err := read("for-each-ref", "--format=%(objectname)%00%(refname:short)%00%(objecttype)", "refs/heads/")
	if err != nil {
		return repo, nil, err
	}
	for line := range strings.SplitSeq(refs, "\n") {
		parts := strings.Split(line, "\x00")
		if len(parts) == 3 && parts[2] == "commit" && reviewObjectID.MatchString(parts[0]) {
			bases = append(bases, reviewBase{label: "Branch · " + parts[1], oid: parts[0]})
		}
	}
	return repo, bases, repo.checkScope()
}

var errReviewWorkspaceChanged = errors.New("the session workspace changed; refresh the review")

func (repo reviewRepo) openScope() (*os.Root, error) {
	path := filepath.Join(repo.root, repo.scope)
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return nil, errReviewWorkspaceChanged
	}
	root, err := os.OpenRoot(repo.root)
	if err != nil {
		return nil, errReviewWorkspaceChanged
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(repo.rootInfo, info) {
		return nil, errReviewWorkspaceChanged
	}
	scope, err := root.OpenRoot(repo.scope)
	if err != nil {
		return nil, errReviewWorkspaceChanged
	}
	info, err = scope.Stat(".")
	if err != nil || !os.SameFile(repo.scopeInfo, info) {
		scope.Close()
		return nil, errReviewWorkspaceChanged
	}
	return scope, nil
}

func (repo reviewRepo) checkScope() error {
	scope, err := repo.openScope()
	if err != nil {
		return err
	}
	return scope.Close()
}

// Git can apply configured clean and process filters while comparing disk
// files. Read the checkout's index and objects through a separate Git dir so
// repository config never participates in worktree reads.
func (repo reviewRepo) readOnly() (reviewRepo, error) {
	dir, err := os.MkdirTemp("", "quill-git-review-")
	if err != nil {
		return repo, err
	}
	repo.metadata = dir
	config := "[core]\nrepositoryformatversion = 0\n"
	if repo.format == "sha256" {
		config = "[core]\nrepositoryformatversion = 1\n[extensions]\nobjectformat = sha256\n"
	}
	if err := os.Mkdir(filepath.Join(dir, "refs"), 0700); err != nil {
		repo.close()
		return repo, err
	}
	if err := os.Mkdir(filepath.Join(dir, "objects"), 0700); err != nil {
		repo.close()
		return repo, err
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(config), 0600); err != nil {
		repo.close()
		return repo, err
	}
	if err := os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/quill-review-empty\n"), 0600); err != nil {
		repo.close()
		return repo, err
	}
	return repo, nil
}

func (repo reviewRepo) close() {
	_ = os.RemoveAll(repo.metadata)
}

func (repo reviewRepo) git(ctx context.Context, limit int, args ...string) (string, bool, error) {
	env := []string{"GIT_DIR=" + repo.metadata, "GIT_WORK_TREE=" + repo.root,
		"GIT_INDEX_FILE=" + repo.index, "GIT_OBJECT_DIRECTORY=" + repo.objects}
	return reviewGit(ctx, repo.root, env, limit, args...)
}

func reviewDiffArgs(base reviewBase, staged bool, output, path string) []string {
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames",
		"--ignore-submodules=dirty", "--no-relative", output}
	if staged {
		args = append(args, "--cached")
		if base.oid != "" {
			args = append(args, base.oid)
		}
	}
	return append(args, "--", path)
}

func (repo reviewRepo) contains(path string) bool {
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || path == "." {
		return false
	}
	return repo.scope == "." || strings.HasPrefix(path, repo.scope+string(os.PathSeparator))
}

func (repo reviewRepo) files(ctx context.Context, base reviewBase) ([]reviewFile, bool, error) {
	if err := repo.checkScope(); err != nil {
		return nil, false, err
	}
	repo, err := repo.readOnly()
	if err != nil {
		return nil, false, err
	}
	defer repo.close()
	files := make(map[string]reviewFile)
	var truncated bool
	for _, staged := range []bool{true, false} {
		args := reviewDiffArgs(base, staged, "--name-status", repo.scope)
		args = slices.Insert(args, len(args)-2, "-z")
		out, cut, err := repo.git(ctx, reviewListLimit, args...)
		if err != nil {
			return nil, false, err
		}
		truncated = truncated || cut
		fields := strings.Split(out, "\x00")
		for i := 0; i+2 < len(fields); i += 2 {
			status, path := fields[i], fields[i+1]
			if !repo.contains(path) {
				continue
			}
			file := files[path]
			file.path = path
			if staged {
				file.staged = status
			} else {
				file.working = status
			}
			files[path] = file
		}
	}
	out, cut, err := repo.git(ctx, reviewListLimit, "ls-files", "--others", "--exclude-standard", "-z", "--", repo.scope)
	if err != nil {
		return nil, false, err
	}
	truncated = truncated || cut
	parts := strings.Split(out, "\x00")
	for _, path := range parts[:len(parts)-1] {
		if repo.contains(path) {
			file := files[path]
			file.path, file.untracked = path, true
			files[path] = file
		}
	}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	if len(paths) > 2000 {
		paths, truncated = paths[:2000], true
	}
	result := make([]reviewFile, 0, len(paths))
	for _, path := range paths {
		result = append(result, files[path])
	}
	if err := repo.checkScope(); err != nil {
		return nil, false, err
	}
	return result, truncated, nil
}

func (repo reviewRepo) patch(ctx context.Context, base reviewBase, file reviewFile) (string, error) {
	if !repo.contains(file.path) {
		return "", errors.New("the selected path is outside the session workspace")
	}
	scope, err := repo.openScope()
	if err != nil {
		return "", err
	}
	defer scope.Close()
	repo, err = repo.readOnly()
	if err != nil {
		return "", err
	}
	defer repo.close()
	var sections []string
	for _, staged := range []bool{true, false} {
		if staged && file.staged == "" || !staged && file.working == "" {
			continue
		}
		out, truncated, err := repo.git(ctx, reviewDiffLimit, reviewDiffArgs(base, staged, "--patch", file.path)...)
		if err != nil {
			return "", err
		}
		if truncated {
			out += "\n… Patch limit reached.\n"
		}
		heading := "Unstaged · index → working tree"
		if staged {
			heading = base.label + " → index"
		}
		sections = append(sections, heading+"\n"+firstNonEmpty(out, "No patch currently available. Refresh changes.")+"\n")
	}
	if file.untracked {
		sections = append(sections, "Untracked · working tree\n"+repo.untrackedText(scope, file.path))
	}
	if err := repo.checkScope(); err != nil {
		return "", err
	}
	return strings.Join(sections, "\n"), nil
}

func (repo reviewRepo) untrackedText(root *os.Root, path string) string {
	rel, err := filepath.Rel(repo.scope, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "File is outside the session workspace."
	}
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return "No text preview for symlinks or special files."
	}
	f, err := root.Open(rel)
	if err != nil {
		return "Cannot open the file."
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return "The file changed. Refresh changes."
	}
	data, err := io.ReadAll(io.LimitReader(f, reviewDiffLimit+utf8.UTFMax))
	if err != nil {
		return "Cannot read the file."
	}
	valid := utf8.Valid(data)
	if !valid && len(data) > reviewDiffLimit {
		for end := len(data) - 1; end >= len(data)-utf8.UTFMax; end-- {
			valid = valid || utf8.Valid(data[:end])
		}
	}
	if bytes.ContainsRune(data, 0) || !valid {
		return "Binary file."
	}
	text := string(data)
	if len(data) > reviewDiffLimit {
		text = strings.ToValidUTF8(string(data[:reviewDiffLimit]), "�") + "\n… Preview limit reached."
	}
	if text == "" {
		return "Empty file."
	}
	return text
}
