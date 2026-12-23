package localmcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func fixtureResult(request wireRequest) any {
	switch request.Method {
	case "initialize":
		return map[string]any{"protocolVersion": protocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}}
	case "tools/list":
		return map[string]any{"tools": []Tool{{Name: "measure", Description: "Read a fixture", InputSchema: json.RawMessage(`{"type":"object"}`)}}}
	case "tools/call":
		return map[string]any{"content": []map[string]string{{"type": "text", "text": "fixture measurement"}}}
	default:
		return nil
	}
}

func useFixture(t *testing.T, cfg Config) {
	t.Helper()
	c, err := Open(context.Background(), t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	list, err := c.Tools(context.Background())
	if err != nil || len(list) != 1 || list[0].Name != "measure" {
		t.Fatalf("tools %v, %v", list, err)
	}
	value, err := c.Call(context.Background(), list[0].Name, json.RawMessage(`{}`))
	if err != nil || value != "fixture measurement" {
		t.Fatalf("result %q, %v", value, err)
	}
}

func TestHTTPMCPProtocol(t *testing.T) {
	t.Setenv("QUILL_MCP_FIXTURE_TOKEN", "fixture-token")
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("missing explicit configuration token")
		}
		if r.Method == http.MethodDelete {
			if r.Header.Get("Mcp-Session-Id") != "fixture-session" {
				t.Error("missing session header on close")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req wireRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "fixture-session")
		} else if r.Header.Get("Mcp-Session-Id") != "fixture-session" || r.Header.Get("MCP-Protocol-Version") != protocolVersion {
			t.Error("missing negotiated session headers")
		}
		if req.ID == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		out := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": fixtureResult(req)}
		if req.Method == "tools/list" {
			w.Header().Set("Content-Type", "text/event-stream")
			data, _ := json.Marshal(out)
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", data)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(s.Close)
	useFixture(t, Config{Name: "fixture", URL: s.URL, TokenEnv: "QUILL_MCP_FIXTURE_TOKEN"})
}

func TestStdioMCPProtocol(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUILL_MCP_STDIO_FIXTURE", "1")
	t.Setenv("QUILL_MCP_PRIVATE_ENV", "private-fixture")
	useFixture(t, Config{Name: "fixture", Command: path, Args: []string{"-test.run=^TestStdioMCPFixture$"}, Env: []string{"QUILL_MCP_STDIO_FIXTURE"}})
}

func TestStdioMCPFixture(_ *testing.T) {
	if os.Getenv("QUILL_MCP_STDIO_FIXTURE") != "1" {
		return
	}
	if os.Getenv("QUILL_MCP_PRIVATE_ENV") != "" {
		os.Exit(2)
	}
	s := bufio.NewScanner(os.Stdin)
	e := json.NewEncoder(os.Stdout)
	for s.Scan() {
		var request wireRequest
		if json.Unmarshal(s.Bytes(), &request) != nil {
			os.Exit(3)
		}
		if request.ID == 0 {
			continue
		}
		if e.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": fixtureResult(request)}) != nil {
			os.Exit(4)
		}
	}
	os.Exit(0)
}

func TestMCPConfigRejectsAmbientAndNonlocalHTTP(t *testing.T) {
	for _, c := range []Config{
		{Name: "fixture", URL: "http://example.test/mcp"},
		{Name: "fixture", URL: "https://user@example.test/mcp"},
		{Name: "fixture", URL: "https://example.test/mcp?q=secret"},
		{Name: "fixture", Command: "some-tool"},
		{Name: "fixture", Command: "/some-tool", Env: []string{"BAD=VALUE"}},
	} {
		if err := c.Validate(); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid MCP configuration unexpectedly accepted or exposed a secret: %v", err)
		}
	}
}
