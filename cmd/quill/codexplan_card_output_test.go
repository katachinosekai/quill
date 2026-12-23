package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/katachinosekai/quill/internal/chat"
	"github.com/katachinosekai/quill/internal/protocol"
)

func TestCompletedCodexReplyProducesPlanCard(t *testing.T) {
	const steps = "1. Check the current local backend.\n2. Test the proposed route.\n\n"
	const approve = "Can I run steps 1–2? Yes (recommended) or no?"
	for _, tc := range []struct {
		name, text string
		card       bool
	}{
		{"completed assistant reply", steps + "**" + approve + "**", true},
		{"plain question tool display", "1. Approve this change?\n\n" + steps + approve + "\n\n- Yes, change the route.\n- No, keep it.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &deskSession{codex: true, conv: chat.New()}
			s.conv.AddUser("Review the proposed route.")
			content, err := json.Marshal(tc.text)
			if err != nil {
				t.Fatal(err)
			}
			s.conv.Apply(&protocol.Event{Type: "assistant", Message: &protocol.Message{ID: "fixture-plan", Content: content}})
			s.conv.Apply(&protocol.Event{Type: "result", Subtype: "success"})
			addCodexPlanCard(s)
			item := livePlan(s.conv)
			if (item != nil) != tc.card {
				t.Fatalf("plan card present = %v, want %v", item != nil, tc.card)
			}
			if tc.card {
				a := planItemApproval(s, item)
				if a == nil || !slices.Equal(a.Options, []string{"Yes", "No"}) || a.Recommended != 0 {
					t.Fatalf("approval choices: %+v", a)
				}
			}
		})
	}
}
