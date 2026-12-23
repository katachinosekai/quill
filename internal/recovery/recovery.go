// Package recovery decides which completed turns can be used in a fresh local
// recovery draft. Callers supply verified lifecycle and access evidence.
package recovery

import "strings"

// Outcome must come from parent-turn lifecycle metadata. Assistant prose,
// transport errors and child events cannot establish Success or Rejected.
type Outcome uint8

const (
	Unknown Outcome = iota
	Success
	Failed
	Rejected
)

// Range identifies a half-open span in the caller's local history snapshot.
// The caller must use the same snapshot when preparing a draft.
type Range struct {
	First int
	End   int
}

type Turn struct {
	ID string
	Range
	Outcome Outcome
}

// Effects covers the rejected turn only. Inspected means that tool, file,
// approval and background activity were all consistently observed.
type Effects struct {
	Inspected        bool
	ToolActivity     bool
	FileChanges      bool
	PendingApprovals bool
	UnfinishedWork   bool
}

type TaskClaims uint8

const (
	ClaimsUnknown TaskClaims = iota
	NoClaims
	ExistingClaims
)

type OriginalAccess uint8

const (
	AccessUnknown OriginalAccess = iota
	NoOriginalAccess
	HasOriginalAccess
)

// Recipient eligibility concerns the proposed draft only. OriginalAccess
// describes whether that recipient may already reach the source independently.
type Recipient struct {
	ID             string
	Eligible       bool
	OriginalAccess OriginalAccess
}

type Input struct {
	Turns          []Turn
	HistorySize    int
	RejectedTurnID string
	Effects        Effects
	Claims         TaskClaims
	Recipient      Recipient
}

type Status uint8

const (
	ManualReview Status = iota
	ReadyToPrepare
)

type Decision struct {
	Status              Status
	RejectedTurnID      string
	RejectedFirst       int
	LastSuccessfulTurn  string
	DraftRanges         []Range
	Recipient           Recipient
	EffectsReviewNeeded bool
	ClaimsReviewNeeded  bool
	Recommendations     []string
}

const PreparedNotice = "Guardrail triggered. Recovery draft prepared from the last successful turn."

// Notice reports success only once a fresh local draft was actually prepared.
func (d Decision) Notice(prepared bool) string {
	if d.Status == ReadyToPrepare && prepared && d.LastSuccessfulTurn != "" && len(d.DraftRanges) != 0 {
		return PreparedNotice
	}
	return "Guardrail triggered. Review the original session and prepare a recovery draft manually."
}

// Assess excludes the rejected turn and everything after it. Gaps and earlier
// turns without confirmed success never contribute history to the draft.
// Recommendations describe source-side actions the draft cannot resolve.
func Assess(in Input) Decision {
	d := Decision{Recipient: in.Recipient}
	d.inspectSource(in.Effects, in.Claims)
	rejected, ok := findRejection(in)
	if !ok {
		d.Recommendations = append(d.Recommendations, "Identify the rejected parent turn and the earlier completed turns in the original session.")
		return d
	}
	d.RejectedTurnID, d.RejectedFirst = rejected.ID, rejected.First

	var ranges []Range
	for _, turn := range in.Turns {
		if turn.ID == rejected.ID {
			break
		}
		if turn.Outcome == Success {
			d.LastSuccessfulTurn = turn.ID
			ranges = append(ranges, turn.Range)
		}
	}
	if len(ranges) == 0 {
		d.Recommendations = append(d.Recommendations, "No successful prior turn was verified. Write a fresh draft using locally reviewed context.")
		return d
	}
	if strings.TrimSpace(in.Recipient.ID) == "" || !in.Recipient.Eligible {
		d.Recommendations = append(d.Recommendations, "Confirm the intended recipient is eligible to receive the proposed recovery draft.")
		return d
	}
	switch in.Recipient.OriginalAccess {
	case NoOriginalAccess:
		d.Recommendations = append(d.Recommendations, "Keep the original session and workspace outside the recovery recipient's scope.")
	case HasOriginalAccess:
		d.Recommendations = append(d.Recommendations, "Use a fresh recipient session. Review the recipient's existing access to the original workspace separately.")
	default:
		d.Recommendations = append(d.Recommendations, "Check whether the recipient can reach the original workspace before using the recovery draft.")
	}
	d.Status, d.DraftRanges = ReadyToPrepare, ranges
	return d
}

func findRejection(in Input) (Turn, bool) {
	var rejected Turn
	if strings.TrimSpace(in.RejectedTurnID) == "" || in.HistorySize < 1 {
		return rejected, false
	}
	end := 0
	seen := make(map[string]bool, len(in.Turns))
	for _, turn := range in.Turns {
		if strings.TrimSpace(turn.ID) == "" || seen[turn.ID] || turn.First < end || turn.End <= turn.First || turn.End > in.HistorySize {
			return Turn{}, false
		}
		seen[turn.ID], end = true, turn.End
		if turn.ID == in.RejectedTurnID && turn.Outcome == Rejected {
			rejected = turn
		}
	}
	return rejected, rejected.ID != ""
}

func (d *Decision) inspectSource(effects Effects, claims TaskClaims) {
	if !effects.Inspected {
		d.EffectsReviewNeeded = true
		d.Recommendations = append(d.Recommendations, "Check the original workspace, tool results and outstanding approvals because rejected-turn activity is incomplete or unknown.")
	}
	if effects.ToolActivity || effects.FileChanges {
		d.EffectsReviewNeeded = true
		d.Recommendations = append(d.Recommendations, "Inspect the rejected turn's tool actions and current file changes. Reconcile any changes before relying on the draft.")
	}
	if effects.PendingApprovals || effects.UnfinishedWork {
		d.EffectsReviewNeeded = true
		d.Recommendations = append(d.Recommendations, "Resolve pending approvals and unfinished work in the original session.")
	}
	switch claims {
	case NoClaims:
	case ExistingClaims:
		d.ClaimsReviewNeeded = true
		d.Recommendations = append(d.Recommendations, "Have the current kmem task owner review the existing claims before assigning or resuming work in the recovery session.")
	default:
		d.ClaimsReviewNeeded = true
		d.Recommendations = append(d.Recommendations, "Check current kmem task claims with their owner before assigning work to the recovery session.")
	}
}
