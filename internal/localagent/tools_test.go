package localagent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceTools(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "sub", "notes.md"), []byte("first\nsecond\nsecond\n"), 0640); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	tools := workspaceTools(root)
	run := func(name string, args any) (string, error) {
		t.Helper()
		tool := findTool(tools, name)
		if tool == nil || !json.Valid(tool.InputSchema) {
			t.Fatalf("invalid tool schema: %s", name)
		}
		return tool.Run(context.Background(), raw(args))
	}
	if result, err := run("Read", map[string]any{"file_path": "sub/notes.md", "offset": 2, "limit": 1}); err != nil || result != "2: second\n" {
		t.Fatalf("read returned %q, %v", result, err)
	}
	if result, err := run("Glob", map[string]any{"pattern": "**/*.md"}); err != nil || result != "sub/notes.md\n" {
		t.Fatalf("glob returned %q, %v", result, err)
	}
	if result, err := run("Grep", map[string]any{"pattern": "s.cond", "glob": "**/*.md"}); err != nil || !strings.Contains(result, "sub/notes.md:3:second") {
		t.Fatalf("grep returned %q, %v", result, err)
	}
	args := map[string]any{"file_path": "sub/notes.md", "old_string": "second", "new_string": "updated"}
	if _, err := run("Edit", args); err == nil {
		t.Fatal("edit accepted multiple matches")
	}
	args["replace_all"] = true
	if _, err := run("Edit", args); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(workspace, "sub", "notes.md")
	if data, err := os.ReadFile(target); err != nil || string(data) != "first\nupdated\nupdated\n" {
		t.Fatalf("unexpected edit: %q, %v", data, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0640 {
		t.Fatalf("permissions changed: %v, %v", info, err)
	}
	if _, err := run("Write", map[string]any{"file_path": filepath.Join(outside, "escape"), "content": "escape"}); err == nil {
		t.Fatal("write accepted out-of-workspace path")
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "link")); err != nil {
		t.Logf("symlinks unavailable: %v", err)
		return
	}
	if _, err := run("Write", map[string]any{"file_path": "link/escape", "content": "escape"}); err == nil {
		t.Fatal("write accepted symlink traversal")
	}
	external := filepath.Join(outside, "external.txt")
	if err := os.WriteFile(external, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("Read", map[string]any{"file_path": "link/external.txt"}); err == nil {
		t.Fatal("read accepted symlink traversal")
	}
}

func TestContextCompactionKeepsToolPairs(t *testing.T) {
	text := strings.Repeat("x", historyTarget)
	old := []apiMessage{{"user", raw(text)}, {"assistant", raw("old answer")}}
	current := []apiMessage{
		{"user", raw("new turn")},
		{"assistant", json.RawMessage(`[{"type":"tool_use","id":"tool","name":"Read","input":{}}]`)},
		{"user", json.RawMessage(`[{"type":"tool_result","tool_use_id":"tool","content":"result"}]`)},
		{"assistant", raw("new answer")},
	}
	compacted := compactHistory(append(old, current...))
	if len(compacted) != 4 || string(compacted[0].Content) != `"new turn"` || !isToolResult(compacted[2].Content) {
		t.Fatalf("invalid compacted history: %+v", compacted)
	}
}
