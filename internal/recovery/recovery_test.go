package recovery

import (
	"slices"
	"strings"
	"testing"
)

func fixture() Input {
	return Input{
		Turns: []Turn{
			{ID: "completed-1", Range: Range{0, 3}, Outcome: Success},
			{ID: "prior-error", Range: Range{3, 5}, Outcome: Failed},
			{ID: "completed-2", Range: Range{5, 9}, Outcome: Success},
			{ID: "rejected", Range: Range{9, 12}, Outcome: Rejected},
			{ID: "subsequent", Range: Range{12, 17}, Outcome: Success},
		},
		HistorySize: 17, RejectedTurnID: "rejected", Effects: Effects{Inspected: true}, Claims: NoClaims,
		Recipient: Recipient{ID: "same-backend:fresh-draft", Eligible: true, OriginalAccess: NoOriginalAccess},
	}
}

func TestRecoveryKeepsOnlySuccessfulPriorRanges(t *testing.T) {
	d := Assess(fixture())
	if d.Status != ReadyToPrepare || !slices.Equal(d.DraftRanges, []Range{{0, 3}, {5, 9}}) ||
		d.RejectedFirst != 9 || d.RejectedTurnID != "rejected" || d.LastSuccessfulTurn != "completed-2" {
		t.Fatalf("unexpected decision: %#v", d)
	}
	if d.EffectsReviewNeeded || d.ClaimsReviewNeeded || d.Notice(false) == PreparedNotice || d.Notice(true) != PreparedNotice {
		t.Fatalf("unexpected source check or notice: %#v", d)
	}
}

func TestRecoveryRequiresReliableRejectionAndPriorSuccess(t *testing.T) {
	for name, edit := range map[string]func(*Input){
		"missing identity": func(in *Input) { in.RejectedTurnID = "" },
		"unknown identity": func(in *Input) { in.RejectedTurnID = "missing" },
		"generic failure":  func(in *Input) { in.Turns[3].Outcome = Failed },
		"unconfirmed prior results": func(in *Input) {
			in.Turns[0].Outcome, in.Turns[2].Outcome = Unknown, Unknown
		},
		"overlapping ranges":   func(in *Input) { in.Turns[2].End = 10 },
		"unavailable snapshot": func(in *Input) { in.HistorySize = 8 },
		"ambiguous identity":   func(in *Input) { in.Turns[4].ID = "rejected" },
	} {
		t.Run(name, func(t *testing.T) {
			in := fixture()
			edit(&in)
			d := Assess(in)
			if d.Status != ManualReview || len(d.DraftRanges) != 0 || d.Notice(true) == PreparedNotice {
				t.Fatalf("unreliable recovery selected: %#v", d)
			}
		})
	}
}

func TestRecoveryFlagsEffectsAndKmemOwnership(t *testing.T) {
	for _, effects := range []Effects{
		{},
		{Inspected: true, ToolActivity: true},
		{Inspected: true, FileChanges: true},
		{Inspected: true, PendingApprovals: true},
		{Inspected: true, UnfinishedWork: true},
	} {
		in := fixture()
		in.Effects, in.Claims = effects, ExistingClaims
		d := Assess(in)
		if d.Status != ReadyToPrepare || !d.EffectsReviewNeeded || !d.ClaimsReviewNeeded ||
			!strings.Contains(strings.Join(d.Recommendations, "\n"), "current kmem task owner") {
			t.Fatalf("source review missing: %#v", d)
		}
	}
	in := fixture()
	in.Claims = ClaimsUnknown
	if d := Assess(in); !d.ClaimsReviewNeeded || d.EffectsReviewNeeded {
		t.Fatalf("uncertainty lost: %#v", d)
	}
}

func TestRecoveryKeepsRecipientAccessSeparateFromCutoff(t *testing.T) {
	in := fixture()
	in.Recipient.OriginalAccess = HasOriginalAccess
	d := Assess(in)
	if d.Status != ReadyToPrepare || d.RejectedFirst != 9 || len(d.DraftRanges) != 2 ||
		!strings.Contains(strings.Join(d.Recommendations, "\n"), "existing access") {
		t.Fatalf("original access must be reported separately: %#v", d)
	}
	in.Recipient.Eligible = false
	d = Assess(in)
	if d.Status != ManualReview || d.RejectedFirst != 9 || d.LastSuccessfulTurn != "completed-2" || len(d.DraftRanges) != 0 {
		t.Fatalf("ineligible recipient was granted a draft: %#v", d)
	}
}
