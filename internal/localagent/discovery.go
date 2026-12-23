package localagent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

const (
	toolSearchName    = "ToolSearch"
	maxSelectedTools  = 6
	maxSearchMatches  = 3
	maxDiscoveryQuery = 160
	maxDeferredSchema = 48 << 10
)

func discoverable(tool *Tool, mode string) bool {
	return tool != nil && tool.Deferred && (mode != "plan" || tool.ReadOnly) &&
		len(tool.InputSchema)+len(tool.Name)+len(tool.Description) <= maxDeferredSchema
}

func (e *engine) offeredTools(mode string) []Tool {
	hasSearch := false
	for i := range e.tools {
		if discoverable(&e.tools[i], mode) {
			hasSearch = true
			break
		}
	}
	out := make([]Tool, 0, len(e.tools))
	for _, tool := range e.tools {
		if mode == "plan" && !tool.ReadOnly || tool.Name == toolSearchName && !hasSearch {
			continue
		}
		if tool.Deferred && (!discoverable(&tool, mode) || !slices.Contains(e.selected, tool.Name)) {
			continue
		}
		out = append(out, tool)
	}
	return out
}

func (e *engine) selectTool(name string) {
	if index := slices.Index(e.selected, name); index >= 0 {
		e.selected = slices.Delete(e.selected, index, index+1)
	}
	e.selected = append(e.selected, name)
	if len(e.selected) > maxSelectedTools {
		e.selected = slices.Delete(e.selected, 0, 1)
	}
}

func (e *engine) searchTool() Tool {
	return Tool{
		Name:        toolSearchName,
		Description: "Find available deferred tools by exact name or a short descriptive hint. Successful matches add tool schemas to the next request. Call the matched tool separately.",
		InputSchema: schema(`"query":{"type":"string","minLength":1,"maxLength":160}`, "query"),
		ReadOnly:    true,
		Run:         e.searchTools,
	}
}

func (e *engine) searchTools(ctx context.Context, input json.RawMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var args struct{ Query string }
	if json.Unmarshal(input, &args) != nil || len(args.Query) > maxDiscoveryQuery {
		return "", errors.New("ToolSearch requires an exact name or short search hint")
	}
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return "", errors.New("ToolSearch requires an exact name or short search hint")
	}
	mode := *e.mode.Load()
	var matches []string
	if tool := findTool(e.tools, query); discoverable(tool, mode) {
		matches = []string{tool.Name}
	} else {
		words := strings.Fields(strings.ToLower(query))
		for i := range e.tools {
			tool := &e.tools[i]
			if discoverable(tool, mode) && matchesHints(tool, words) {
				matches = append(matches, tool.Name)
				if len(matches) == maxSearchMatches {
					break
				}
			}
		}
	}
	if len(matches) == 0 {
		return "", errors.New("no available deferred Local tools matched")
	}
	for _, name := range matches {
		e.selectTool(name)
	}
	return string(raw(struct {
		Tools []string `json:"tools"`
	}{matches})), nil
}

func matchesHints(tool *Tool, words []string) bool {
	text := strings.ToLower(tool.Name + " " + tool.Description)
	for _, word := range words {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}
