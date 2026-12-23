package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/katachinosekai/quill/internal/localagent"
	"github.com/katachinosekai/quill/internal/protocol"
	"github.com/katachinosekai/quill/internal/session"
	"github.com/katachinosekai/quill/internal/transcript"
)

func TestDirectLocalHistoryRetainsRouteAndBlocksNewEndpoint(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	id := session.NewUUID()
	log := filepath.Join(root, "sessions", id+".jsonl")
	history := filepath.Join(root, "context", id+".json")
	route := directLocalRoute("local:dev/model-a")
	launch := directLocalLaunch{
		Engine: localagent.Options{
			Cwd: cwd, Endpoint: "http://localhost:11434", APIKey: "demo-secret",
			HistoryPath: history, SessionID: id,
		},
		Transcript: log, Route: route,
	}
	f, err := openDirectLocalTranscript(launch)
	if err != nil {
		t.Fatal(err)
	}
	tape := &directLocalTranscript{file: f, cwd: cwd}
	source := append(protocol.UserMessage("hello local"), protocol.Initialize("startup")...)
	input := &directLocalInput{reader: bufio.NewReader(bytes.NewReader(source)), history: tape}
	if copied, err := io.ReadAll(input); err != nil || !bytes.Equal(copied, source) {
		t.Fatalf("bridge input mismatch: %q, %v", copied, err)
	}
	var wire bytes.Buffer
	output := &directLocalOutput{out: &wire, history: tape}
	for _, part := range []string{
		"{\"type\":\"system\",\"subtype\":\"init\",\"permissionMode\":\"plan\"}\n",
		"{\"type\":\"control_response\",\"response\":{\"secret\":\"demo-secret\"}}\n",
		"{\"type\":\"assistant\",\"message\":{\"id\":\"reply\",\"content\":[",
		"{\"type\":\"text\",\"text\":\"local answer\"}]}}\n",
	} {
		if _, err := io.WriteString(output, part); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "demo-secret") || !strings.Contains(wire.String(), "demo-secret") {
		t.Fatal("the control response should travel only through the session pipe")
	}
	infos, err := transcript.NewScanner(root).Scan()
	if err != nil || len(infos) != 1 || infos[0].Entrypoint != transcript.DirectLocalEntrypoint ||
		infos[0].Model != route || infos[0].Mode != "plan" || infos[0].Messages != 2 || infos[0].Cwd != cwd {
		t.Fatalf("scanner lost Direct local identity: %v, %v", infos, err)
	}
	conv, err := transcript.Load(log)
	if err != nil || conv.Mode != "plan" || countMessages(conv) != 2 {
		t.Fatalf("transcript did not recover mode and messages: %v", err)
	}
	launch.Engine.Endpoint = "http://localhost:12001"
	if changed, err := openDirectLocalTranscript(launch); err == nil {
		changed.Close()
		t.Fatal("another provider could open the existing session's history")
	}
}

func TestDirectLocalStartupDataExcludedFromHandoff(t *testing.T) {
	opts := session.Options{BridgeArgs: []string{directLocalCommand}, StartupInput: []byte("demo-secret")}
	raw, err := json.Marshal(session.Handoff{Opts: opts})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("demo-secret")) || strings.Contains(strings.Join(opts.Args(), " "), "demo-secret") {
		t.Fatal("launch configuration entered command arguments or keeper metadata")
	}
}
