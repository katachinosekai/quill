package localagent

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/katachinosekai/quill/internal/protocol"
)

const (
	historyTarget = 96 << 10
	historyLimit  = 24 << 20
)

type sessionHistory struct {
	Messages []apiMessage `json:"messages"`
	Selected []string     `json:"selected_tools,omitempty"`
}

func loadHistory(path string) (sessionHistory, error) {
	if path == "" {
		return sessionHistory{}, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return sessionHistory{}, nil
	}
	if err != nil {
		return sessionHistory{}, errors.New("could not open Local session history")
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() >= historyLimit {
		return sessionHistory{}, errors.New("invalid Local session history file")
	}
	var data json.RawMessage
	if err := json.NewDecoder(io.LimitReader(f, historyLimit)).Decode(&data); err != nil {
		return sessionHistory{}, errors.New("could not read Local session history")
	}
	var history sessionHistory
	if len(data) > 0 && data[0] == '[' {
		err = json.Unmarshal(data, &history.Messages)
	} else {
		err = json.Unmarshal(data, &history)
	}
	if err != nil {
		return sessionHistory{}, errors.New("could not read Local session history")
	}
	history.Messages = compactHistory(history.Messages)
	return history, nil
}

func saveHistory(path string, history sessionHistory) error {
	if path == "" {
		return nil
	}
	history.Messages = compactHistory(history.Messages)
	data, err := json.Marshal(history)
	if err != nil || len(data) >= historyLimit {
		return errors.New("Local session history exceeded the size limit")
	}
	if err := writeHistory(path, data); err != nil {
		return errors.New("could not save Local session history")
	}
	return nil
}

func writeHistory(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".local-history-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func compactHistory(history []apiMessage) []apiMessage {
	pos, size := 0, 0
	haveCurrent := false
	for i := len(history) - 1; i >= 0; i-- {
		size += len(history[i].Content) + 32
		if history[i].Role != "user" || isToolResult(history[i].Content) {
			continue
		}
		if haveCurrent && size > historyTarget {
			return history[pos:]
		}
		pos = i
		haveCurrent = true
	}
	return history[pos:]
}

func isToolResult(content json.RawMessage) bool {
	if !strings.HasPrefix(strings.TrimSpace(string(content)), "[") {
		return false
	}
	blocks := protocol.ParseContent(content)
	return len(blocks) > 0 && blocks[0].Type == "tool_result"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "\n[output truncated]"
}
