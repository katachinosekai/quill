package localagent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/katachinosekai/quill/internal/protocol"
)

type harness struct {
	writer *io.PipeWriter
	reader *io.PipeReader
	events chan *protocol.Event
	done   chan error
}

func launch(t *testing.T, opts Options) *harness {
	t.Helper()
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	h := &harness{writer, reader, make(chan *protocol.Event, 64), make(chan error, 1)}
	go func() {
		err := Run(opts, input, output)
		_ = output.Close()
		h.done <- err
	}()
	go func() {
		defer close(h.events)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			event, err := protocol.ParseLine(scanner.Bytes())
			if err == nil {
				h.events <- event
			}
		}
	}()
	t.Cleanup(func() {
		_ = h.writer.Close()
		_ = h.reader.Close()
	})
	if event := h.next(t, "system"); event.SessionID != opts.SessionID || event.Model != opts.Model || event.Cwd != opts.Cwd {
		t.Fatalf("invalid init: %+v", event)
	}
	return h
}

func (h *harness) send(t *testing.T, line []byte) {
	t.Helper()
	if _, err := h.writer.Write(line); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) next(t *testing.T, kind string) *protocol.Event {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case e, ok := <-h.events:
			if !ok {
				t.Fatalf("engine exited before %s", kind)
			}
			if e.Type == kind {
				return e
			}
		case <-timeout:
			t.Fatalf("timeout waiting for %s", kind)
		}
	}
}

func (h *harness) close(t *testing.T) {
	t.Helper()
	_ = h.writer.Close()
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("engine did not exit")
	}
}

func TestDirectToolRoundAndResume(t *testing.T) {
	root := t.TempDir()
	history := filepath.Join(t.TempDir(), "context.json")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prefix/v1/messages" || r.Header.Get("anthropic-version") != "2023-06-01" ||
			r.Header.Get("x-api-key") != "fixture" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Errorf("invalid direct request: %s", r.URL.Path)
		}
		var req struct {
			Model, System string
			Stream        bool
			Messages      []apiMessage
			Tools         []Tool
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		if req.Model != "fixture-model" || !req.Stream || len(req.Tools) < 5 || !strings.Contains(req.System, "additional context") {
			t.Errorf("invalid Messages payload: %+v", req)
		}
		last := req.Messages[len(req.Messages)-1]
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"type":"message_start","message":{"id":"provider-id","role":"assistant","content":[],"usage":{"input_tokens":21,"output_tokens":0}}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"provider-tool","name":"Write","input":{}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\":\"example.txt\","}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"content\":\"hello\"}"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":10}}

data: {"type":"message_stop"}

`)
		case 2:
			if !strings.Contains(string(last.Content), `"tool_use_id":"provider-tool"`) || !strings.Contains(string(last.Content), "Updated example.txt") {
				t.Errorf("tool outcome did not retain provider ID: %s", last.Content)
			}
			fallthrough
		case 3:
			if requests.Load() == 3 && (len(req.Messages) != 5 || !strings.Contains(string(last.Content), "next turn")) {
				t.Errorf("conversation did not resume: %+v", req.Messages)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"role":"assistant","id":"provider-id","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}`)
		default:
			t.Error("unexpected additional request")
		}
	}))
	defer server.Close()
	opts := Options{Cwd: root, SessionID: "session", Endpoint: server.URL + "/prefix/v1", APIKey: "fixture",
		Model: "fixture-model", HistoryPath: history, Prompt: "additional context"}
	h := launch(t, opts)
	h.send(t, protocol.Initialize("init"))
	h.next(t, "control_response")
	h.send(t, protocol.UserMessage("make the file"))
	stream := h.next(t, "stream_event")
	assistant := h.next(t, "assistant")
	permission := h.next(t, "control_request")
	if stream.APIMessageID == "" || stream.APIMessageID != assistant.Message.ID || permission.Request.ToolUseID != assistant.Message.Blocks()[0].ID {
		t.Fatal("stream, assistant and permission identifiers did not match")
	}
	if _, err := os.Stat(filepath.Join(root, "example.txt")); !os.IsNotExist(err) {
		t.Fatal("tool executed before host approval")
	}
	h.send(t, protocol.PermissionResponse("unmatched", protocol.Allow, permission.Request, ""))
	h.send(t, protocol.PermissionResponse(permission.RequestID, protocol.Allow, permission.Request, ""))
	tools := h.next(t, "user")
	if got := tools.Message.Blocks()[0].ToolUseID; got != permission.Request.ToolUseID {
		t.Fatalf("UI tool ID mismatch: %s", got)
	}
	if result := h.next(t, "result"); result.IsError || result.Result != "done" || result.Usage.InputTokens != 21 {
		t.Fatalf("unexpected result: %+v", result)
	}
	h.close(t)
	if data, err := os.ReadFile(filepath.Join(root, "example.txt")); err != nil || string(data) != "hello" {
		t.Fatalf("write failed: %q %v", data, err)
	}
	reopened := launch(t, opts)
	reopened.send(t, protocol.UserMessage("next turn"))
	if result := reopened.next(t, "result"); result.IsError {
		t.Fatalf("resumed turn failed: %+v", result)
	}
	reopened.close(t)
}

func TestDenyAndChangeMode(t *testing.T) {
	root := t.TempDir()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		count := requests.Add(1)
		if count < 4 {
			fmt.Fprint(w, `{"role":"assistant","content":[{"type":"tool_use","id":"reused","name":"Write","input":{"file_path":"blocked","content":"bad"}}],"stop_reason":"tool_use"}`)
			var request struct {
				Tools  []Tool
				System string
			}
			_ = json.Unmarshal(body, &request)
			if (findTool(request.Tools, "Write") != nil) != (count < 3) ||
				strings.Contains(request.System, "Plan mode") != (count >= 3) {
				t.Errorf("incorrect mode capability: %s", body)
			}
			if count == 2 && !strings.Contains(string(body), "explicit denial from Quill") {
				t.Errorf("missing denied tool result: %s", body)
			}
			return
		}
		if !strings.Contains(string(body), "tool is unavailable in Plan mode") || !strings.Contains(string(body), `"is_error":true`) {
			t.Errorf("missing denied tool result: %s", body)
		}
		fmt.Fprint(w, `{"role":"assistant","content":[{"type":"text","text":"read only"}],"stop_reason":"end_turn"}`)
	}))
	defer server.Close()
	h := launch(t, Options{Cwd: root, Endpoint: server.URL, Model: "fixture"})
	h.send(t, protocol.UserMessage("write a file"))
	permission := h.next(t, "control_request")
	h.send(t, protocol.PermissionResponse(permission.RequestID, protocol.Deny, permission.Request, "explicit denial from Quill"))
	permission = h.next(t, "control_request")
	h.send(t, protocol.SetPermissionMode("mode", "plan"))
	if event := h.next(t, "permission-mode"); event.PermissionMode != "plan" {
		t.Fatalf("missing mode event: %+v", event)
	}
	h.send(t, protocol.PermissionResponse(permission.RequestID, protocol.Allow, permission.Request, ""))
	if result := h.next(t, "result"); result.IsError || result.Result != "read only" {
		t.Fatalf("unexpected result: %+v", result)
	}
	h.close(t)
	if _, err := os.Stat(filepath.Join(root, "blocked")); !os.IsNotExist(err) {
		t.Fatalf("mode change failed to block writes: %v", err)
	}
}

func TestInterruptPreservesCoherentHistory(t *testing.T) {
	history := filepath.Join(t.TempDir(), "context.json")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"role":"assistant","content":[{"type":"tool_use","id":"provider-tool","name":"Read","input":{"file_path":"example.txt"}}],"stop_reason":"tool_use"}`)
	}))
	defer server.Close()
	h := launch(t, Options{Cwd: t.TempDir(), Endpoint: server.URL, Model: "fixture", HistoryPath: history})
	h.send(t, protocol.UserMessage("read the file"))
	h.next(t, "control_request")
	h.send(t, protocol.Interrupt("stop"))
	h.next(t, "control_response")
	if result := h.next(t, "result"); result.TerminalReason != "aborted" {
		t.Fatalf("unexpected stop result: %+v", result)
	}
	h.close(t)
	saved, err := loadHistory(history)
	messages := saved.Messages
	if err != nil || len(messages) != 3 || !strings.Contains(string(messages[2].Content), `"tool_use_id":"provider-tool"`) ||
		!strings.Contains(string(messages[2].Content), `"is_error":true`) {
		t.Fatalf("interrupted tool history is incomplete: %+v %v", messages, err)
	}
}

func TestInterruptCancelsProviderAndFailureDoesNotRetry(t *testing.T) {
	cancelled := make(chan struct{})
	requests := atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"type":"message_start","message":{"id":"msg","role":"assistant","content":[]}}

`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(cancelled)
			return
		}
		http.Error(w, "private backend detail", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	h := launch(t, Options{Cwd: t.TempDir(), Endpoint: server.URL + "/v1/messages", Model: "fixture"})
	h.send(t, protocol.UserMessage("first"))
	h.next(t, "stream_event")
	h.send(t, protocol.Interrupt("stop"))
	h.next(t, "control_response")
	if result := h.next(t, "result"); result.TerminalReason != "aborted" {
		t.Fatalf("provider request was not interrupted: %+v", result)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("endpoint did not observe cancellation")
	}
	h.send(t, protocol.UserMessage("second"))
	if result := h.next(t, "result"); !result.IsError || !strings.Contains(result.Result, "HTTP 503") ||
		strings.Contains(result.Result, "private backend detail") {
		t.Fatalf("unexpected HTTP diagnostic: %+v", result)
	}
	h.close(t)
	if requests.Load() != 2 {
		t.Fatalf("unexpected background requests: %d", requests.Load())
	}
}
