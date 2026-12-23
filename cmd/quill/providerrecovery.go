package main

import (
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/chat"
	"github.com/katachinosekai/quill/internal/protocol"
	"github.com/katachinosekai/quill/internal/recovery"
	"github.com/katachinosekai/quill/internal/session"
)

type providerRecoveryTurn struct {
	ref         recovery.Turn
	first, last *chat.Item
	proc        *session.Process
	completed   time.Time
}

func (t providerRecoveryTurn) retained(items []*chat.Item) bool {
	return t.first != nil && t.ref.First >= 0 && t.ref.First < t.ref.End && t.ref.End <= len(items) &&
		items[t.ref.First] == t.first && items[t.ref.End-1] == t.last
}

type providerRecoveryState struct {
	active, latestSuccess providerRecoveryTurn
	refusalSeen, paused   bool
	draft                 *providerRecoveryDraft
}

type providerRecoveryDraft struct {
	decision recovery.Decision
	text     string
}

type savedProviderRecovery struct {
	Decision recovery.Decision `json:"decision"`
	Text     string            `json:"text,omitempty"`
	Paused   bool              `json:"paused,omitempty"`
}

func (s providerRecoveryState) saveDraft() *savedProviderRecovery {
	if s.draft == nil {
		return nil
	}
	return &savedProviderRecovery{Decision: s.draft.decision, Text: s.draft.text, Paused: s.paused}
}

func (s *providerRecoveryState) restoreDraft(saved *savedProviderRecovery) {
	if saved != nil {
		s.draft = &providerRecoveryDraft{decision: saved.Decision, text: saved.Text}
		s.paused = saved.Paused
	}
}

func (d *desk) providerRecoveryEligible(s *deskSession) bool {
	return s != nil && s.conv != nil && d.sessions[s.id] == s && s.remote == nil && !isHiddenSession(s) &&
		s.terminal == nil && s.agentHandoff == nil && s.kmemSave == nil && s.endWait == nil && !s.rcOn
}

func (d *desk) beginProviderRecoveryTurn(s *deskSession, item *chat.Item, ordinary, idle bool) {
	state := &s.providerRecovery
	state.active = providerRecoveryTurn{}
	if !ordinary || !d.providerRecoveryEligible(s) {
		return
	}
	state.paused = false
	if !idle || item == nil || len(s.conv.Items) == 0 || s.conv.Items[len(s.conv.Items)-1] != item {
		return
	}
	state.refusalSeen = false
	i := len(s.conv.Items) - 1
	state.active = providerRecoveryTurn{
		ref:   recovery.Turn{ID: fmt.Sprint(item.Seq), Range: recovery.Range{First: i, End: i + 1}},
		first: item, last: item, proc: s.proc,
	}
}

// observeProviderRecovery runs before Conversation.Apply cancels approval cards
// and finalizes tool activity. Only parent results finish a tracked user turn.
func (d *desk) observeProviderRecovery(s *deskSession, ev *protocol.Event) bool {
	if ev.IsSidechain || ev.IsSubagent() || !d.providerRecoveryEligible(s) {
		return false
	}
	state := &s.providerRecovery
	if ev.IsProviderRefusal() {
		state.refusalSeen = true
	}
	if ev.Type != "result" || ev.Subtype == protocol.ResultContinuing {
		if ev.Type == "user" && !ev.IsMeta && ev.Message != nil {
			for _, block := range ev.Message.Blocks() {
				if block.Type == "text" || block.Type == "image" {
					state.active = providerRecoveryTurn{}
					break
				}
			}
		}
		return false
	}
	refused := state.refusalSeen
	state.refusalSeen = false
	turn := state.active
	state.active = providerRecoveryTurn{}
	items := s.conv.Items
	validTurn := turn.retained(items) && turn.proc == s.proc && !strings.HasPrefix(ev.TerminalReason, "aborted")
	if !refused {
		if validTurn && providerRecoverySucceeded(s, ev) {
			turn.ref.Outcome, turn.ref.End, turn.last = recovery.Success, len(items), items[len(items)-1]
			turn.completed = time.Now()
			state.latestSuccess = turn
		}
		return false
	}
	state.paused = true
	input := recovery.Input{
		HistorySize: len(items), Effects: providerRecoveryEffects(s, turn.ref.First, validTurn), Claims: recovery.ClaimsUnknown,
		Recipient: recovery.Recipient{ID: s.id + ":local-draft", Eligible: true, OriginalAccess: recovery.AccessUnknown},
	}
	topic := d.org.Kmem[s.id]
	if topic == "" && (d.kmemOff || d.kmemRun == nil && kmemBin() == "") {
		input.Claims = recovery.NoClaims
	}
	previous := state.latestSuccess
	if validTurn && previous.retained(items) && previous.ref.End <= turn.ref.First {
		input.Turns = append(input.Turns, previous.ref)
	}
	if validTurn {
		turn.ref.Outcome, turn.ref.End = recovery.Rejected, len(items)
		input.RejectedTurnID = turn.ref.ID
		input.Turns = append(input.Turns, turn.ref)
	}
	draft := &providerRecoveryDraft{decision: recovery.Assess(input)}
	state.draft = draft
	if draft.decision.Status != recovery.ReadyToPrepare {
		return true
	}
	draft.text = fmt.Sprintf("Quill-generated recovery draft\n\nWorking folder: %s\nLast successful turn: %s (message %s in the original session)\n\nReview the original turn to confirm the goal, completed work, and next step. Check the working folder for later changes.\n",
		s.cwd, previous.completed.Local().Format(time.RFC1123), previous.ref.ID)

	if topic != "" && !d.kmemOff {
		go func() {
			checkpoint := d.loadRecoveryCheckpoint(topic, previous.completed)
			if checkpoint == "" {
				return
			}
			d.do(func() {
				if !d.kmemOff && d.sessions[s.id] == s && s.providerRecovery.draft == draft && d.org.Kmem[s.id] == topic {
					draft.text += "\nEarlier kmem checkpoint for local review\n\n" + checkpoint
					d.keepSession(s)
				}
			})
		}()
	}
	return true
}

// Only saved state fields are eligible. The rendered handoff can include
// linked records that changed after the snapshot timestamp.
func (d *desk) loadRecoveryCheckpoint(name string, cutoff time.Time) string {
	var saved struct {
		Name     string         `json:"name"`
		Snapshot *topicSnapshot `json:"snapshot"`
	}
	if !d.kmemJSON(&saved, "handoff", "get", name) || saved.Name != name || saved.Snapshot == nil ||
		(saved.Snapshot.Name != "" && saved.Snapshot.Name != name) {
		return ""
	}
	if when := saved.Snapshot.savedAt(); when.IsZero() || !when.Before(cutoff) {
		return ""
	}
	state := strings.TrimSpace(strings.Join(saved.Snapshot.States, "\n\n"))
	if len(state) > 64<<10 {
		return ""
	}
	return state
}

func providerRecoverySucceeded(s *deskSession, ev *protocol.Event) bool {
	if ev.IsError || ev.Subtype != "success" && !(s.codex && ev.Subtype == "") {
		return false
	}
	switch ev.TerminalReason {
	case "", "end_turn", "stop_sequence", "stop":
		return true
	default:
		return false
	}
}

func providerRecoveryEffects(s *deskSession, first int, valid bool) recovery.Effects {
	effects := recovery.Effects{
		Inspected:        valid && !s.gateUnsure,
		PendingApprovals: len(s.conv.PendingPermissions()) > 0 || s.planWait || s.pendingRevision != nil,
		UnfinishedWork:   s.conv.Background() > 0 || s.conv.RunningAgents() > 0 || s.codexWorkers || s.codexWaiting,
	}
	if !valid {
		return effects
	}
	for _, item := range s.conv.Items[first:] {
		effects.ToolActivity = effects.ToolActivity || item.Kind == chat.Tool
		effects.FileChanges = effects.FileChanges || len(item.Diff) != 0 || item.DiffPath != ""
		effects.UnfinishedWork = effects.UnfinishedWork || item.Kind == chat.Tool && !item.HasResult
	}
	return effects
}

func (d *desk) providerRecoveryProcessExited(s *deskSession) {
	state := &s.providerRecovery
	state.active = providerRecoveryTurn{}
	if !state.refusalSeen || !d.providerRecoveryEligible(s) {
		state.refusalSeen = false
		return
	}
	state.refusalSeen, state.paused = false, true
	state.draft = &providerRecoveryDraft{decision: recovery.Assess(recovery.Input{
		Effects: providerRecoveryEffects(s, 0, false), Claims: recovery.ClaimsUnknown,
	})}
	d.flashProviderRecovery(s, state.draft.decision.Notice(false))
}

func (d *desk) flashProviderRecovery(s *deskSession, message string) {
	if pane := d.paneFor(s); pane != nil && d.split() {
		d.flashHint(pane.stats, message)
	} else if d.current == s {
		d.flashHint(d.folder, message)
	}
}

func (d *desk) offerRecoveryDraft(s *deskSession) {
	if s == nil || d.sessions[s.id] != s || s.providerRecovery.draft == nil {
		return
	}
	draft := s.providerRecovery.draft
	label := inspectorText(draft.decision.Notice(draft.text != "") + "\n\n" + strings.Join(draft.decision.Recommendations, "\n\n"))
	if draft.text == "" {
		dialog.ShowCustom("Review session recovery", "Close", label, d.win)
		return
	}
	entry := widget.NewMultiLineEntry()
	entry.SetMinRowsVisible(8)
	entry.SetText(draft.text)
	panel := dialog.NewCustomConfirm("Review local recovery draft", "Copy draft", "Close", container.NewBorder(label, nil, nil, nil, entry), func(ok bool) {
		if ok {
			d.app.Clipboard().SetContent(entry.Text)
		}
	}, d.win)
	panel.Resize(fyne.NewSize(670, 530))
	panel.Show()
}
