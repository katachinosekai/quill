package localagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/katachinosekai/quill/internal/localserver"
)

// RunHelper makes a single request to the owner's selected Direct local model.
// Only the supplied name and task enter its prompt. The reply stays with the caller.
func RunHelper(ctx context.Context, config localserver.Config, name, task string) (string, error) {
	name, task = strings.TrimSpace(name), strings.TrimSpace(task)
	if name == "" || len(name) > 80 || strings.ContainsAny(name, "\r\n") || task == "" || len(task) > 16<<10 {
		return "", errors.New("enter a helper name up to 80 bytes and a task up to 16 KiB")
	}
	if err := localserver.Validate(config); err != nil {
		return "", err
	}
	provider, err := directProvider(config.URL, config.APIKey)
	if err != nil {
		return "", err
	}
	defer provider.client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	message, err := provider.request(ctx, config.Model,
		"You are a Quill Direct local helper. Answer the supplied task using the text provided. Return your answer as text.",
		[]apiMessage{{Role: "user", Content: raw("Helper name: " + name + "\n\n" + task)}},
		nil, func(json.RawMessage) error { return nil })
	if err != nil {
		return "", err
	}
	var result strings.Builder
	for _, block := range message.Blocks() {
		switch block.Type {
		case "text":
			result.WriteString(block.Text)
		case "tool_use", "server_tool_use", "mcp_tool_use":
			return "", errors.New("the helper returned an unsupported tool request")
		}
	}
	answer := strings.TrimSpace(result.String())
	if answer == "" {
		return "", errors.New("the helper returned no text")
	}
	if len(answer) > 64<<10 {
		return "", errors.New("the helper reply exceeded 64 KiB")
	}
	return answer, nil
}
