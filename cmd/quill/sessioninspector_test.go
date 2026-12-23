package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"fyne.io/fyne/v2"

	"github.com/katachinosekai/quill/internal/chat"
)

func TestSessionInspectorDesktopContextKeepsPairedNotice(t *testing.T) {
	h := newHarness(t)
	h.ui(func() {
		s := h.d.createSession(h.proj, "default", "default")
		h.d.open(s.id)
		s.conv.Stats.ContextUsed = 300
		s.conv.Stats.ContextMax = 1000
		if !h.d.runLocalCommandIn(s, h.d.input, "/context") {
			t.Fatal("Desktop context was not recognized")
		}
		text := labelsIn([]fyne.CanvasObject{h.w.Canvas().Overlays().Top()})
		if !strings.Contains(text, "Session inspector") || !strings.Contains(text, "Provider-reported: context") {
			t.Fatalf("inspector: %s", text)
		}
		h.d.escapeOverlay()
		if !h.d.runLocalCommandFor(s, "/context") || h.w.Canvas().Overlays().Top() != nil {
			t.Fatal("paired command did not remain a notice")
		}
		last := s.conv.Items[len(s.conv.Items)-1]
		if last.Kind != chat.Notice || !strings.Contains(last.Text, "30%") {
			t.Fatalf("paired notice: %+v", last)
		}
	})
}

func TestSessionInspectorMCPShowsOnlyReportedStatus(t *testing.T) {
	ctx := context.Background()
	claude := func(context.Context, map[string]any) (json.RawMessage, error) {
		return json.RawMessage(`{"mcpServers":[{"name":"test","status":"connected","scope":"project","error":"https://example.test/token"}]}`), nil
	}
	lines, err := inspectorMCP(ctx, false, false, claude)
	if err != nil || strings.Join(lines, "\n") != "test · connected · project" {
		t.Fatalf("Claude MCP: %v, %v", lines, err)
	}
	calls := 0
	codex := func(_ context.Context, args map[string]any) (json.RawMessage, error) {
		calls++
		if calls == 1 && args["cursor"] == nil {
			return json.RawMessage(`{"data":[{"name":"first","runtimeStatus":"ready","tools":{"inspect":{}}}],"nextCursor":"p2"}`), nil
		}
		if calls == 2 && args["cursor"] == "p2" {
			return json.RawMessage(`{"data":[{"name":"second","authStatus":"needs-auth"}]}`), nil
		}
		t.Fatalf("unexpected Codex request: %v", args)
		return nil, nil
	}
	lines, err = inspectorMCP(ctx, true, true, codex)
	if err != nil || strings.Join(lines, "\n") != "first · 1 tools · ready\ninspect\nsecond · 0 tools · needs-auth" {
		t.Fatalf("Codex MCP: %v, %v", lines, err)
	}
}

func TestGitReviewDraftTargetsOwningTab(t *testing.T) {
	h := newHarness(t)
	h.ui(func() {
		target := h.d.createSession(h.proj, "default", "default")
		visible := h.d.createSession(h.proj, "default", "default")
		h.d.open(target.id)
		h.d.input.SetText("Existing target draft")
		h.d.open(visible.id)
		h.d.input.SetText("Visible draft")
		target.queue = []string{"Queued draft"}
		h.d.appendGitReviewDraft(target, "Feedback")
		if h.d.input.Text != "Visible draft" || target.queue[0] != "Queued draft" || target.proc != nil {
			t.Fatal("feedback changed another tab, queue, or began a turn")
		}
		h.d.open(target.id)
		if h.d.input.Text != "Existing target draft\n\nFeedback" {
			t.Fatalf("owning draft: %q", h.d.input.Text)
		}
	})
}
