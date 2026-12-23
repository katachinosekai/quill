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

	"github.com/katachinosekai/quill/internal/localserver"
	"github.com/katachinosekai/quill/internal/protocol"
)

func TestDirectLocalBlockedToolCannotBeDiscoveredOrExecuted(t *testing.T) {
	const denied = "mcp__fixture__blocked"
	const allowed = "mcp__fixture__available"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools    []Tool
			Messages []apiMessage
			System   string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if findTool(req.Tools, denied) != nil || !strings.Contains(req.System, "Owner-configured skill: fixture") {
			t.Error("provider received blocked tool or lacked configured skill")
		}
		switch requests.Add(1) {
		case 1:
			fmt.Fprintf(w, `{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"search","name":"ToolSearch","input":{"query":%q}},{"type":"tool_use","id":"forced","name":%q,"input":{}}]}`, denied, denied)
		case 2:
			last := string(req.Messages[len(req.Messages)-1].Content)
			if !strings.Contains(last, "no available deferred Local tools matched") ||
				!strings.Contains(last, "tool is unavailable in this Local session") {
				t.Errorf("blocked tool was exposed or reached approval: %s", last)
			}
			fmt.Fprint(w, `{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}`)
		default:
			t.Error("unexpected extra tool round")
		}
	}))
	defer server.Close()
	history := filepath.Join(t.TempDir(), "context.json")
	if err := saveHistory(history, sessionHistory{Selected: []string{denied}}); err != nil {
		t.Fatal(err)
	}
	var unexpected atomic.Bool
	run := func(context.Context, json.RawMessage) (string, error) {
		unexpected.Store(true)
		return "", nil
	}
	h := launch(t, Options{
		Endpoint: server.URL, Model: "fixture", Cwd: t.TempDir(), HistoryPath: history,
		DeniedTools: []string{denied}, Prompt: "Owner-configured skill: fixture",
		Tools: []Tool{
			{Name: denied, InputSchema: schema(""), Deferred: true, Run: run},
			{Name: allowed, InputSchema: schema(""), Deferred: true, Run: run},
		},
	})
	h.send(t, protocol.UserMessage("Look up the blocked tool"))
	search := h.next(t, "control_request")
	if search.Request.ToolName != toolSearchName {
		t.Fatalf("denied tool reached host approval: %s", search.Request.ToolName)
	}
	h.send(t, protocol.PermissionResponse(search.RequestID, protocol.Allow, search.Request, ""))
	if result := h.next(t, "result"); result.IsError || result.Result != "done" || unexpected.Load() {
		t.Fatalf("blocked tool attempt affected the outcome: %+v", result)
	}
	h.close(t)
}

func TestDirectLocalHelperSendsOnlyNamedTask(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "demo" {
			t.Errorf("unexpected provider route or auth")
		}
		var req struct {
			Model    string
			Messages []apiMessage
			Tools    []Tool
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Model != "owner-choice" || len(req.Tools) != 0 || len(req.Messages) != 1 ||
			req.Messages[0].Role != "user" || string(req.Messages[0].Content) != `"Helper name: editor\n\nReview this sentence."` {
			t.Errorf("helper request exceeded its explicit scope: %+v", req)
		}
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"edited"}]}`)
		} else {
			fmt.Fprint(w, `{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"x","name":"Write","input":{}}]}`)
		}
	}))
	defer server.Close()
	cfg := localserver.Config{URL: server.URL, Model: "owner-choice", APIKey: "demo"}
	result, err := RunHelper(context.Background(), cfg, "editor", "Review this sentence.")
	if err != nil || result != "edited" {
		t.Fatalf("unexpected helper outcome: %q, %v", result, err)
	}
	result, err = RunHelper(context.Background(), cfg, "editor", "Review this sentence.")
	if err == nil || result != "" || requests.Load() != 2 {
		t.Fatalf("helper accepted or retried a tool request: %q, %v", result, err)
	}
}
