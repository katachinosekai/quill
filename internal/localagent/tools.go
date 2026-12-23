package localagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/katachinosekai/quill/internal/protocol"
)

const (
	maxFileSize      = 4 << 20
	maxSearchEntries = 10000
	maxSearchBytes   = 32 << 20
)

func workspaceTools(root *os.Root) []Tool {
	return []Tool{
		{
			Name: "Read", Description: "Read a workspace text file. Offset is a 1-based line number and limit is a line count.",
			InputSchema: schema(`"file_path":{"type":"string"},"offset":{"type":"integer","minimum":1},"limit":{"type":"integer","minimum":1}`, "file_path"),
			ReadOnly:    true, Run: func(ctx context.Context, input json.RawMessage) (string, error) {
				return readTool(root, input)
			},
		},
		{
			Name: "Glob", Description: "Find workspace file paths matching a glob pattern such as **/*.go.",
			InputSchema: schema(`"pattern":{"type":"string"},"path":{"type":"string"}`, "pattern"),
			ReadOnly:    true, Run: func(ctx context.Context, input json.RawMessage) (string, error) {
				return searchTool(ctx, root, input, false)
			},
		},
		{
			Name: "Grep", Description: "Find matching lines in workspace text files using a Go regular expression and an optional file glob.",
			InputSchema: schema(`"pattern":{"type":"string"},"path":{"type":"string"},"glob":{"type":"string"}`, "pattern"),
			ReadOnly:    true, Run: func(ctx context.Context, input json.RawMessage) (string, error) {
				return searchTool(ctx, root, input, true)
			},
		},
		{
			Name: "Write", Description: "Write a workspace text file. Parent directories must already exist.",
			InputSchema: schema(`"file_path":{"type":"string"},"content":{"type":"string"}`, "file_path", "content"),
			Run: func(ctx context.Context, input json.RawMessage) (string, error) {
				return writeTool(ctx, root, input, false)
			},
		},
		{
			Name: "Edit", Description: "Replace an exact string in a workspace text file. The match must be unique unless replace_all is true.",
			InputSchema: schema(`"file_path":{"type":"string"},"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}`, "file_path", "old_string", "new_string"),
			Run: func(ctx context.Context, input json.RawMessage) (string, error) {
				return writeTool(ctx, root, input, true)
			},
		},
		{
			Name: "AskUserQuestion", Description: "Ask the user one to four questions with two to four options each.",
			InputSchema: schema(`"questions":{"type":"array","minItems":1,"maxItems":4,"items":{"type":"object","required":["question","header","multiSelect","options"],"properties":{"question":{"type":"string"},"header":{"type":"string"},"multiSelect":{"type":"boolean"},"options":{"type":"array","minItems":2,"maxItems":4,"items":{"type":"object","required":["label","description"],"properties":{"label":{"type":"string"},"description":{"type":"string"}}}}}}}`, "questions"),
			ReadOnly:    true, Run: func(ctx context.Context, input json.RawMessage) (string, error) {
				var value struct{ Answers map[string]string }
				if json.Unmarshal(input, &value) != nil || len(value.Answers) == 0 {
					return "", errors.New("no answer was supplied")
				}
				return string(raw(value.Answers)), nil
			},
		},
	}
}

func schema(properties string, required ...string) json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"required":` + string(raw(required)) +
		`,"properties":{` + properties + `}}`)
}

func validQuestions(input json.RawMessage) bool {
	questions := protocol.ParseQuestions(input)
	if len(questions) < 1 || len(questions) > 4 {
		return false
	}
	seenQuestions := make(map[string]bool)
	for _, q := range questions {
		if strings.TrimSpace(q.Header) == "" || strings.TrimSpace(q.Question) == "" || seenQuestions[q.Question] || len(q.Options) < 2 || len(q.Options) > 4 {
			return false
		}
		seenQuestions[q.Question] = true
		seenOptions := make(map[string]bool)
		for _, o := range q.Options {
			if strings.TrimSpace(o.Label) == "" || seenOptions[o.Label] {
				return false
			}
			seenOptions[o.Label] = true
		}
	}
	return true
}

func workspacePath(root *os.Root, name string) (string, error) {
	if filepath.IsAbs(name) {
		relative, err := filepath.Rel(root.Name(), name)
		if err != nil {
			return "", errors.New("path is outside the Local workspace")
		}
		name = relative
	}
	name = filepath.Clean(name)
	if !filepath.IsLocal(name) {
		return "", errors.New("path is outside the Local workspace")
	}
	return name, nil
}

func readText(root *os.Root, name string) (string, fs.FileInfo, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return "", nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > maxFileSize {
		return "", nil, errors.New("expected a regular text file within the size limit")
	}
	f, err := openFileForRead(root, name)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return "", nil, errors.New("file changed while it was being opened")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > maxFileSize || bytes.ContainsRune(data, 0) || !utf8.Valid(data) {
		return "", nil, errors.New("expected a UTF-8 text file within the size limit")
	}
	return string(data), info, nil
}

func readTool(root *os.Root, input json.RawMessage) (string, error) {
	var args struct {
		Path          string `json:"file_path"`
		Offset, Limit int
	}
	if json.Unmarshal(input, &args) != nil || args.Path == "" || args.Limit < 0 || args.Offset < 0 {
		return "", errors.New("invalid Read arguments")
	}
	name, err := workspacePath(root, args.Path)
	if err != nil {
		return "", err
	}
	text, _, err := readText(root, name)
	if err != nil {
		return "", err
	}
	var result strings.Builder
	start := max(1, args.Offset)
	limit := args.Limit
	if limit == 0 {
		limit = 250
	}
	line := 0
	for value := range strings.SplitSeq(text, "\n") {
		line++
		if line < start {
			continue
		}
		if line-start >= limit || result.Len() >= maxToolOutput {
			break
		}
		fmt.Fprintf(&result, "%d: %s\n", line, truncate(value, maxToolOutput))
	}
	return truncate(result.String(), maxToolOutput), nil
}

func searchTool(ctx context.Context, root *os.Root, input json.RawMessage, grep bool) (string, error) {
	var args struct{ Pattern, Path, Glob string }
	if json.Unmarshal(input, &args) != nil || args.Pattern == "" || len(args.Pattern) > 8192 || len(args.Glob) > 1024 {
		return "", errors.New("invalid search arguments")
	}
	name, err := workspacePath(root, args.Path)
	if err != nil {
		return "", err
	}
	pattern := args.Pattern
	var search *regexp.Regexp
	if grep {
		search, err = regexp.Compile(pattern)
		if err != nil {
			return "", errors.New("invalid Grep expression")
		}
		pattern = args.Glob
	}
	if pattern != "" {
		if _, err := path.Match(pattern, ""); err != nil {
			return "", errors.New("invalid search glob")
		}
	}
	var result strings.Builder
	entries := 0
	searchedBytes := 0
	err = fs.WalkDir(root.FS(), filepath.ToSlash(name), func(current string, info fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if current == filepath.ToSlash(name) {
				return err
			}
			return nil
		}
		entries++
		if entries > maxSearchEntries || searchedBytes > maxSearchBytes || result.Len() >= maxToolOutput {
			return fs.SkipAll
		}
		if info.Name() == ".git" && info.IsDir() {
			return fs.SkipDir
		}
		if !info.Type().IsRegular() {
			return nil
		}
		relative, _ := filepath.Rel(name, filepath.FromSlash(current))
		if relative == "." {
			relative = info.Name()
		}
		if pattern != "" && !matchesGlob(pattern, filepath.ToSlash(relative)) {
			return nil
		}
		if !grep {
			fmt.Fprintln(&result, current)
			return nil
		}
		infoBytes, err := info.Info()
		if err != nil || infoBytes.Size() > maxFileSize {
			return nil
		}
		searchedBytes += int(infoBytes.Size())
		if searchedBytes > maxSearchBytes {
			return fs.SkipAll
		}
		text, _, err := readText(root, filepath.FromSlash(current))
		if err != nil {
			return nil
		}
		line := 0
		for value := range strings.SplitSeq(text, "\n") {
			line++
			if search.MatchString(value) {
				fmt.Fprintf(&result, "%s:%d:%s\n", current, line, truncate(value, maxToolOutput))
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if result.Len() >= maxToolOutput {
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if entries > maxSearchEntries || searchedBytes > maxSearchBytes {
		result.WriteString("[search stopped at the workspace scan limit]")
	} else if result.Len() == 0 {
		return "No matches found.", nil
	}
	return truncate(result.String(), maxToolOutput), nil
}

func matchesGlob(pattern, name string) bool {
	segs := strings.Split(name, "/")
	matched := make([]bool, len(segs)+1)
	matched[0] = true
	for part := range strings.SplitSeq(pattern, "/") {
		if part == "**" {
			for i := range segs {
				matched[i+1] = matched[i+1] || matched[i]
			}
			continue
		}
		for i := len(segs) - 1; i >= 0; i-- {
			ok, _ := path.Match(part, segs[i])
			matched[i+1] = ok && matched[i]
		}
		matched[0] = false
	}
	return matched[len(segs)]
}

func writeTool(ctx context.Context, root *os.Root, input json.RawMessage, editing bool) (string, error) {
	var args struct {
		Path       string `json:"file_path"`
		Content    *string
		Old        *string `json:"old_string"`
		New        *string `json:"new_string"`
		ReplaceAll bool    `json:"replace_all"`
	}
	if json.Unmarshal(input, &args) != nil || args.Path == "" {
		return "", errors.New("invalid file change arguments")
	}
	name, err := workspacePath(root, args.Path)
	if err != nil {
		return "", err
	}
	dir, err := changeParent(root, filepath.Dir(name))
	if err != nil {
		return "", err
	}
	defer dir.Close()
	base := filepath.Base(name)
	if strings.EqualFold(base, ".git") || base == "." {
		return "", errors.New("file changes require a regular workspace file")
	}
	text, before, err := readText(dir, base)
	if err != nil && (editing || !errors.Is(err, os.ErrNotExist)) {
		return "", err
	}
	var replacement string
	if editing {
		if args.Old == nil || *args.Old == "" || args.New == nil {
			return "", errors.New("Edit requires old_string and new_string")
		}
		count := strings.Count(text, *args.Old)
		if count == 0 || count > 1 && !args.ReplaceAll {
			return "", errors.New("Edit requires a unique exact match unless replace_all is true")
		}
		if len(text)+count*(len(*args.New)-len(*args.Old)) > maxFileSize {
			return "", errors.New("edited file would exceed the size limit")
		}
		replacement = strings.ReplaceAll(text, *args.Old, *args.New)
	} else {
		if args.Content == nil {
			return "", errors.New("Write requires content")
		}
		replacement = *args.Content
	}
	if len(replacement) > maxFileSize || strings.ContainsRune(replacement, 0) {
		return "", errors.New("file content must be text within the size limit")
	}
	if err := replaceFile(ctx, dir, base, text, replacement, before); err != nil {
		return "", err
	}
	return fmt.Sprintf("Updated %s", name), nil
}

func changeParent(root *os.Root, path string) (*os.Root, error) {
	dir, err := root.OpenRoot(".")
	if err != nil || path == "." {
		return dir, err
	}
	for segment := range strings.SplitSeq(path, string(filepath.Separator)) {
		info, err := dir.Lstat(segment)
		if err != nil || !info.IsDir() || strings.EqualFold(segment, ".git") {
			dir.Close()
			return nil, errors.New("file changes require an existing workspace directory without symlinks or Git metadata")
		}
		child, err := dir.OpenRoot(segment)
		dir.Close()
		if err != nil {
			return nil, err
		}
		opened, err := child.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			child.Close()
			return nil, errors.New("workspace directory changed while it was being opened")
		}
		dir = child
	}
	return dir, nil
}

func replaceFile(ctx context.Context, dir *os.Root, base, original, replacement string, before fs.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	temp := ".quill-local-" + hex.EncodeToString(nonce[:])
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(temp)
	defer f.Close()
	if before != nil {
		if err := f.Chmod(before.Mode().Perm()); err != nil {
			return err
		}
	}
	if _, err := f.WriteString(replacement); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if before == nil {
		// Installation fails atomically if a concurrent writer created base.
		return dir.Link(temp, base)
	}
	current, after, err := readText(dir, base)
	if err != nil || !os.SameFile(before, after) || current != original {
		return errors.New("file changed before the update could be committed")
	}
	return dir.Rename(temp, base)
}
