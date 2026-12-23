package localagent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/katachinosekai/quill/internal/protocol"
)

func TestDeferredToolDiscoveryAndApproval(t *testing.T) {
	const deferred = "mcp__documents__get_document"
	const other = "mcp__documents__delete_document"
	var requests atomic.Int32
	var executions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools    []Tool
			Messages []apiMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		n := requests.Add(1)
		if (findTool(payload.Tools, deferred) != nil) != (n >= 3) ||
			findTool(payload.Tools, other) != nil || findTool(payload.Tools, toolSearchName) == nil {
			t.Errorf("request %d had incorrect tool schemas: %+v", n, payload.Tools)
		}
		last := string(payload.Messages[len(payload.Messages)-1].Content)
		if strings.Contains(last, "tool_reference") {
			t.Error("provider received a tool reference")
		}
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			fmt.Fprint(w, `{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"unknown","name":"ToolSearch","input":{"query":"missing tool"}}]}`)
		case 2:
			if !strings.Contains(last, "no available deferred Local tools matched") {
				t.Errorf("missing unknown lookup failure: %s", last)
			}
			fmt.Fprintf(w, `{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"find","name":"ToolSearch","input":{"query":%q}},{"type":"tool_use","id":"premature","name":%q,"input":{"id":"x"}}]}`, deferred, deferred)
		case 3:
			if !strings.Contains(last, deferred) || !strings.Contains(last, "discover this Local tool with ToolSearch") {
				t.Errorf("discovery did not report match and block early execution: %s", last)
			}
			fmt.Fprintf(w, `{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"approved","name":%q,"input":{"id":"doc-1"}}]}`, deferred)
		case 4:
			if !strings.Contains(last, "host document result") {
				t.Errorf("missing executed tool result: %s", last)
			}
			fallthrough
		case 5:
			fmt.Fprint(w, `{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}`)
		default:
			t.Errorf("unexpected request %d", n)
		}
	}))
	defer server.Close()
	opts := Options{
		Endpoint: server.URL, Model: "fixture", Cwd: t.TempDir(), HistoryPath: filepath.Join(t.TempDir(), "context.json"),
		Tools: []Tool{
			{
				Name: deferred, Description: "Retrieve document by ID", Deferred: true, ReadOnly: true,
				InputSchema: schema(`"id":{"type":"string"}`, "id"),
				Run: func(_ context.Context, input json.RawMessage) (string, error) {
					executions.Add(1)
					if !strings.Contains(string(input), "doc-1") {
						t.Errorf("unexpected approved tool input: %s", input)
					}
					return "host document result", nil
				},
			},
			{
				Name: other, Description: "Delete a document by ID", Deferred: true,
				InputSchema: schema(`"id":{"type":"string"}`, "id"),
				Run: func(_ context.Context, _ json.RawMessage) (string, error) {
					t.Error("unexpected deletion")
					return "", nil
				},
			},
		},
	}
	h := launch(t, opts)
	h.send(t, protocol.UserMessage("locate and retrieve a document"))
	for _, name := range []string{toolSearchName, toolSearchName, deferred} {
		e := h.next(t, "control_request")
		if e.Request.ToolName != name || executions.Load() != 0 {
			t.Fatalf("unexpected approval request or early tool execution: %s", e.Request.ToolName)
		}
		h.send(t, protocol.PermissionResponse(e.RequestID, protocol.Allow, e.Request, ""))
	}
	if result := h.next(t, "result"); result.IsError || executions.Load() != 1 {
		t.Fatalf("unexpected result or execution count: %+v, %d", result, executions.Load())
	}
	h.close(t)

	resumed := launch(t, opts)
	resumed.send(t, protocol.UserMessage("next turn"))
	if result := resumed.next(t, "result"); result.IsError {
		t.Fatalf("resumed turn failed: %+v", result)
	}
	resumed.close(t)
	if requests.Load() != 5 {
		t.Fatalf("unexpected request count: %d", requests.Load())
	}
}

func TestSearchByHintObeysPlanMode(t *testing.T) {
	e := engine{tools: []Tool{
		{Name: "get_document", Description: "Retrieve document", Deferred: true, ReadOnly: true},
		{Name: "change_document", Description: "Retrieve and change document", Deferred: true},
	}}
	mode := "plan"
	e.mode.Store(&mode)
	result, err := e.searchTools(context.Background(), raw(map[string]string{"query": "retrieve document"}))
	if err != nil || !strings.Contains(result, "get_document") || strings.Contains(result, "change_document") {
		t.Fatalf("unexpected Plan discovery: %s, %v", result, err)
	}
}
