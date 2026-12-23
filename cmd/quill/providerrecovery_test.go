package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/katachinosekai/quill/internal/chat"
	"github.com/katachinosekai/quill/internal/protocol"
	"github.com/katachinosekai/quill/internal/recovery"
)

func recoveryDesk() (*desk, *deskSession) {
	s := &deskSession{id: "source", conv: chat.New()}
	return &desk{sessions: map[string]*deskSession{s.id: s}, kmemOff: true, strip: &tabStrip{}}, s
}

func observeTestRecoveryResult(d *desk, s *deskSession, result *protocol.Event) bool {
	refused := d.observeProviderRecovery(s, result)
	s.conv.Apply(result)
	return refused
}

func TestProviderRecoveryPreparesLocalDraftFromCompletedTurn(t *testing.T) {
	d, s := recoveryDesk()
	d.beginProviderRecoveryTurn(s, s.conv.AddUser("earlier private request"), true, true)
	observeTestRecoveryResult(d, s, &protocol.Event{Type: "result", Subtype: "success", TerminalReason: "end_turn"})
	completed := s.providerRecovery.latestSuccess.completed
	if completed.IsZero() {
		t.Fatal("successful parent result did not set the checkpoint boundary")
	}
	d.beginProviderRecoveryTurn(s, s.conv.AddUser("rejected private request"), true, true)
	s.conv.Apply(&protocol.Event{Type: "control_request", RequestID: "pending", Request: &protocol.ControlRequest{
		Subtype: "can_use_tool", ToolName: "Write",
	}})
	s.queue = []string{"already queued"}
	refusal := &protocol.Event{Type: "result", TerminalReason: "refusal", IsError: true}
	if !observeTestRecoveryResult(d, s, refusal) {
		t.Fatal("structured parent refusal was ignored")
	}
	draft := s.providerRecovery.draft
	if draft == nil || draft.decision.Status != recovery.ReadyToPrepare || draft.decision.Notice(draft.text != "") != recovery.PreparedNotice ||
		!draft.decision.EffectsReviewNeeded || !strings.Contains(draft.text, completed.Local().Format(time.RFC1123)) || strings.Contains(draft.text, "private") {
		t.Fatalf("unexpected recovery draft: %#v", draft)
	}
	d.flushQueue(s)
	if !s.providerRecovery.paused || len(s.queue) != 1 || d.current != nil || len(d.sessions) != 1 || len(s.conv.PendingPermissions()) != 0 {
		t.Fatal("recovery must be local and preserve the original queue and normal terminal approval cleanup")
	}
	state := &restoreState{}
	d.saveSessions(state)
	raw, err := json.Marshal(state.Meta[s.id])
	if err != nil {
		t.Fatal(err)
	}
	var saved sessMeta
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	restored := &deskSession{}
	restored.providerRecovery.restoreDraft(saved.ProviderRecovery)
	if !restored.providerRecovery.paused || restored.providerRecovery.draft == nil ||
		restored.providerRecovery.draft.text != draft.text || strings.Contains(string(raw), "private") {
		t.Fatal("the recovery record should survive handover without adding raw conversation")
	}
}

func TestProviderRecoveryRequiresTrustedTerminalParentEvidence(t *testing.T) {
	d, s := recoveryDesk()
	d.beginProviderRecoveryTurn(s, s.conv.AddUser("earlier request"), true, true)
	observeTestRecoveryResult(d, s, &protocol.Event{Type: "result", Subtype: "success"})
	d.beginProviderRecoveryTurn(s, s.conv.AddUser("next request"), true, true)
	child := "subagent"
	if d.observeProviderRecovery(s, &protocol.Event{Type: "result", TerminalReason: "refusal", ParentToolUseID: &child}) {
		t.Fatal("child refusal triggered recovery")
	}
	if observeTestRecoveryResult(d, s, &protocol.Event{Type: "result", IsError: true, Result: "refusal"}) || s.providerRecovery.draft != nil {
		t.Fatal("unstructured error triggered recovery")
	}
	d.beginProviderRecoveryTurn(s, s.conv.AddUser("authored request"), false, true)
	if d.observeProviderRecovery(s, &protocol.Event{Type: "system", Subtype: "model_refusal_no_fallback"}) || s.providerRecovery.draft != nil {
		t.Fatal("nonterminal metadata prepared a recovery draft")
	}
	if !observeTestRecoveryResult(d, s, &protocol.Event{Type: "result", IsError: true}) {
		t.Fatal("terminal result should report the prior structured refusal")
	}
	if draft := s.providerRecovery.draft; draft == nil || draft.text != "" || draft.decision.Status != recovery.ManualReview {
		t.Fatalf("unattributed terminal refusal did not fall back to manual review: %#v", draft)
	}
}

func TestProviderRecoveryDoesNotUseUnconfirmedEarlierTurn(t *testing.T) {
	d, s := recoveryDesk()
	d.beginProviderRecoveryTurn(s, s.conv.AddUser("earlier request"), true, true)
	observeTestRecoveryResult(d, s, &protocol.Event{Type: "result", Subtype: "success", TerminalReason: "max_tokens"})
	d.beginProviderRecoveryTurn(s, s.conv.AddUser("new request"), true, true)
	observeTestRecoveryResult(d, s, &protocol.Event{Type: "result", TerminalReason: "refusal", IsError: true})
	draft := s.providerRecovery.draft
	if draft == nil || draft.text != "" || draft.decision.Status != recovery.ManualReview || draft.decision.Notice(true) == recovery.PreparedNotice {
		t.Fatalf("an unsuccessful earlier turn was used for recovery: %#v", draft)
	}
}

func TestRecoveryCheckpointUsesStrictlyEarlierSavedState(t *testing.T) {
	cutoff := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		label, outer, inner, saved, state, want string
	}{
		{"earlier", "fixture", "fixture", cutoff.Add(-time.Second).Format(time.RFC3339), "earlier saved state", "earlier saved state"},
		{"equal", "fixture", "fixture", cutoff.Format(time.RFC3339), "equal", ""},
		{"later", "fixture", "fixture", cutoff.Add(time.Second).Format(time.RFC3339), "later", ""},
		{"wrong handoff", "other", "fixture", cutoff.Add(-time.Second).Format(time.RFC3339), "earlier", ""},
		{"wrong snapshot", "fixture", "other", cutoff.Add(-time.Second).Format(time.RFC3339), "earlier", ""},
		{"invalid timestamp", "fixture", "fixture", "invalid", "earlier", ""},
		{"oversized state", "fixture", "fixture", cutoff.Add(-time.Second).Format(time.RFC3339), strings.Repeat("x", 64<<10+1), ""},
	} {
		t.Run(tt.label, func(t *testing.T) {
			d := &desk{kmemRun: func(tool string, args ...string) (string, error) {
				switch tool + " " + strings.Join(args, " ") {
				case "kmem version --json":
					return snapVersion113, nil
				case "kmem handoff get fixture --json":
					raw, err := json.Marshal(map[string]any{
						"api": 1, "name": tt.outer, "text": "rendered live context",
						"snapshot": map[string]any{"name": tt.inner, "saved": tt.saved, "states": []string{tt.state}},
					})
					return string(raw), err
				default:
					t.Errorf("unexpected command %s %v", tool, args)
					return "", nil
				}
			}}
			if got := d.loadRecoveryCheckpoint("fixture", cutoff); got != tt.want {
				t.Fatalf("saved checkpoint mismatch: got %d bytes, expected %d", len(got), len(tt.want))
			}
		})
	}
}
