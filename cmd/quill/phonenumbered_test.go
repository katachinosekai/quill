package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/katachinosekai/quill/internal/chat"
)

func TestPhoneNumberedMixedAnswers(t *testing.T) {
	_, qs := multiChoiceQs("7. Which report? Answers: The initial report. | The final report. (recommended)\n9. What else should I check?")
	wire := numberedQuestionsJSON(qs)
	if len(wire) != 2 || wire[0].ID != "1" || wire[0].Num != "7" || wire[0].Recommended != 1 || wire[1].ID != "2" || wire[1].Num != "9" || wire[1].Kind != qText {
		t.Fatalf("mixed questions: %+v", wire)
	}
	for _, tc := range []struct{ raw, want string }{
		{`{"1": 1}`, "Question 7: I pick the second option: The final report."},
		{`{"1": 1, "2": "Check the\n timing."}`, "Question 7: I pick the second option: The final report.\nQuestion 9: Check the timing."},
		{`{"1": 1, "2": 2}`, ""},
		{`{"1": 4, "2": "Check the timing."}`, ""},
		{`{"1": "1"}`, ""},
		{`{"1": null}`, ""},
		{`{"1": 1, "2": null}`, ""},
		{`{"1": 1, "9": "Check the timing."}`, ""},
	} {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.raw), &raw); err != nil {
			t.Fatal(err)
		}
		got, err := parseNumberedQuestionAnswers(qs, raw)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%s: got %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
}

func TestPhoneNumberedQuestionsIncrementalSupersession(t *testing.T) {
	card := &chat.Item{Seq: 1, Kind: chat.Assistant, Text: "1. Which report? Answers: The initial report. | The final report.\n2. What else should I check?"}
	status := &chat.Item{Seq: 2, Kind: chat.Assistant, Text: "The report is ready."}
	newQuestion := &chat.Item{Seq: 3, Kind: chat.Assistant, Text: "What should I check next?"}
	s := &deskSession{conv: &chat.Conversation{Items: []*chat.Item{card}}}
	track := newItemTrack(time.Now())
	track.update(s)
	cardRevision := track.irev[card.Seq]
	s.conv.Items = append(s.conv.Items, status)
	track.update(s)
	if openSessionChoiceItem(s) != card || track.irev[card.Seq] != cardRevision {
		t.Fatal("an assistant status update should leave the answer card open")
	}
	s.conv.Items = append(s.conv.Items, newQuestion)
	track.update(s)
	if openSessionChoiceItem(s) != newQuestion || track.irev[card.Seq] <= cardRevision {
		t.Fatal("a new question should close the previous card in incremental sync")
	}
}
