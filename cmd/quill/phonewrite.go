package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/katachinosekai/quill/internal/chat"
	"github.com/katachinosekai/quill/internal/folders"
	"github.com/katachinosekai/quill/internal/protocol"
)

type apiErr struct {
	status int
	code   string
	msg    string
}

func (e *apiErr) Error() string { return e.msg }

func badReq(msg string) *apiErr   { return &apiErr{http.StatusBadRequest, "bad_request", msg} }
func notFound(msg string) *apiErr { return &apiErr{http.StatusNotFound, "not_found", msg} }
func stale(msg string) *apiErr    { return &apiErr{http.StatusConflict, "stale", msg} }

// apiOpenTopic: new-session "openTopic": an existing topic's slug, or the
// title of a new one (exactly one).
type apiOpenTopic struct {
	Topic string `json:"topic"`
	New   string `json:"new"`
}

type writeBody struct {
	Start     *apiStart           `json:"start"`
	OpenTopic *apiOpenTopic       `json:"openTopic"`
	Text      string              `json:"text"`
	RequestID string              `json:"requestId"`
	Seq       int                 `json:"seq"`
	Action    string              `json:"action"`
	Answers   map[string][]string `json:"answers"`
	Index     *int                `json:"index"`
	Choice    *int                `json:"choice"` // approvePlan: index into the plan item's request.choices
	// approvePlan: index into the plan item's request.approval.options; a
	// stop option is rejectPlan
	ApprovalChoice *int `json:"approvalChoice"`
	// approvePlan or answerQuestions: answers by question ID ("yes"/"no",
	// option index, option indexes, or text)
	PlanAnswers map[string]json.RawMessage `json:"planAnswers"`
	// approvePlan: also turn auto-approve on for the session (autoapprove.go)
	KeepApproving bool    `json:"keepApproving"`
	Folder        string  `json:"folder"`
	Backend       string  `json:"backend"`
	Model         string  `json:"model"`
	Mode          string  `json:"mode"`
	Title         *string `json:"title"`
	Project       *string `json:"project"`
	Old           bool    `json:"old"`
	FromHandoff   bool    `json:"fromHandoff"`
	// Change: POST /phone/quill/settings/undo, the number of a Changes entry.
	Change        *int `json:"change"`
	OperatorEpoch *int `json:"operatorEpoch"`
}

func (a *phoneAPI) write(w http.ResponseWriter, r *http.Request, path string, parts []string) {
	known := path == "usage/resume" || path == "sessions/new" ||
		len(parts) == 3 && parts[0] == "session" && (slices.Contains([]string{"send", "answer", "interrupt", "auto-approve-off"}, parts[2]) || slices.Contains(menuActions, parts[2])) ||
		len(parts) == 4 && parts[0] == "session" && parts[2] == "queue" && (parts[3] == "delete" || parts[3] == "send-now") ||
		len(parts) == 3 && parts[0] == "handoffs" && (parts[2] == "resume" || parts[2] == "delete")
	if !known {
		folders.WriteError(w, http.StatusNotFound, "not_found", "unknown path")
		return
	}
	var in writeBody
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		folders.WriteError(w, http.StatusBadRequest, "bad_request", "body must be a JSON object")
		return
	}
	if len(in.Text) > apiTextMax {
		folders.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "text over 32 KiB")
		return
	}
	phone := folders.PhoneID(r)
	if len(parts) >= 3 && parts[0] == "session" {
		a.preload(parts[1])
	}
	if in.OpenTopic != nil && path == "sessions/new" {
		a.ensureTopics() // reads kmem: off the UI thread
	}
	var out map[string]any
	var fail *apiErr
	a.ui(func() {
		if !a.control(phone) {
			fail = &apiErr{http.StatusForbidden, "control_off", "Let paired devices control sessions is off"}
			return
		}
		switch {
		case path == "usage/resume":
			a.d.resumeFromPause()
			out = map[string]any{"usage": a.usage()}
		case path == "sessions/new":
			out, fail = a.newSession(in)
		case parts[0] == "handoffs":
			if a.d.topicMode() { // handoffs are history only now
				fail = updateRequired()
				return
			}
			out, fail = a.handoffAction(parts[1], parts[2])
		default:
			s := a.d.sessions[parts[1]]
			if s == nil {
				if _, ok := a.d.infos[parts[1]]; ok {
					s = a.d.session(parts[1])
				}
			}
			// The kmem window's assistant is not a phone session: writes to
			// it are refused like an unknown id (B's listings hide it too).
			if s == nil || isHiddenSession(s) || a.d.hiddenID(parts[1], s.cwd) {
				fail = notFound("no session " + parts[1])
				return
			}
			op := ""
			if len(parts) == 4 {
				op = parts[3]
			}
			out, fail = a.sessionWrite(s, parts[2], op, in)
		}
	})
	if fail != nil {
		folders.WriteError(w, fail.status, fail.code, fail.msg)
		return
	}
	a.d.do(a.scan)
	out["v"] = 1
	folders.WriteJSON(w, http.StatusOK, out)
}

// sessionWrite runs one session write (UI thread): send, answer, interrupt,
// queue/{op} or a menu action. The /phone/session/{id}/... routes and the
// kmem assistant's /phone/kmem/assistant/... routes share it.
func (a *phoneAPI) sessionWrite(s *deskSession, action, op string, in writeBody) (map[string]any, *apiErr) {
	switch action {
	case "send":
		return a.send(s, in.Text)
	case "answer":
		return a.answer(s, in)
	case "interrupt":
		if !s.running() {
			return nil, &apiErr{http.StatusConflict, "not_running", "no Claude process"}
		}
		busy := s.conv.Busy || s.proc.Busy()
		a.d.interrupt(s)
		return map[string]any{"wasBusy": busy}, nil
	case "queue":
		return a.queueAction(s, op, in)
	case "auto-approve-off":
		a.d.setAutoApprove(s, false)
		return map[string]any{"autoApprove": false}, nil
	}
	return a.menuAction(s, action, in)
}

func (a *phoneAPI) queueJSON(s *deskSession) []map[string]any {
	q := []map[string]any{}
	for i, t := range s.queue {
		q = append(q, map[string]any{"index": i, "text": t})
	}
	return q
}

func (a *phoneAPI) send(s *deskSession, text string) (map[string]any, *apiErr) {
	d := a.d
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, badReq("text is empty")
	}
	if s.stoppingForAttachedEnd() {
		return nil, &apiErr{http.StatusConflict, "blocked", attachedEndSendBlocked}
	}
	if deviceCommandBlocked(text) {
		return nil, &apiErr{http.StatusConflict, "blocked", "this command opens a desktop window or changes desktop settings; run it on Quill Desktop"}
	}
	if d.runLocalCommandFor(s, text) {
		return map[string]any{"queued": false}, nil
	}
	if legacyLocalNeedsMigration(s) {
		return nil, &apiErr{http.StatusConflict, "blocked", legacyLocalResumeNotice}
	}
	if s.takeover || s.loading || s.terminal != nil && !s.running() {
		return nil, &apiErr{http.StatusConflict, "blocked", "the session is loading, being taken over or open in a terminal"}
	}
	if !s.codex && d.usagePaused && !strings.HasPrefix(text, "/") {
		text = pausedNote + text
	}
	if s.shouldQueue() {
		d.enqueue(s, text)
		return map[string]any{"queued": true, "queue": a.queueJSON(s)}, nil
	}
	d.sendTo(s, text)
	return map[string]any{"queued": false}, nil
}

func findItem(s *deskSession, requestID string, seq int) *chat.Item {
	if n, ok := strings.CutPrefix(requestID, "seq:"); ok {
		seq, _ = strconv.Atoi(n)
		requestID = ""
	}
	if requestID != "" {
		if it := s.conv.Permission(requestID); it != nil {
			return it
		}
		for _, it := range s.conv.Items {
			if it.RequestID == requestID {
				return it
			}
		}
		return nil
	}
	for _, it := range s.conv.Items {
		if it.Seq == seq {
			return it
		}
	}
	return nil
}

func (a *phoneAPI) answer(s *deskSession, in writeBody) (map[string]any, *apiErr) {
	d := a.d
	it := findItem(s, in.RequestID, in.Seq)
	if it == nil {
		return nil, notFound("no such request in this session")
	}
	pending := it.PermState == chat.PermPending
	question := it.Kind == chat.Permission && isQuestion(it)
	switch in.Action {
	case "allow", "allowAlways", "deny":
		if it.Kind != chat.Permission || question && in.Action != "deny" || in.Action == "allowAlways" && !sessionApprovalAvailable(s, it) {
			return nil, badReq(in.Action + " does not fit this item")
		}
		if !pending {
			return nil, stale("the request is no longer pending")
		}
		dec := map[string]protocol.Decision{"allow": protocol.Allow, "allowAlways": protocol.AllowAlways, "deny": protocol.Deny}[in.Action]
		d.answer(s, it, dec)
		if it.PermState == chat.PermPending {
			return nil, &apiErr{http.StatusConflict, "not_running", "the session's Claude process is not running"}
		}
		if in.Action == "deny" && strings.TrimSpace(in.Text) != "" {
			a.send(s, in.Text)
		}
	case "approvePlan", "rejectPlan":
		if it.Kind != chat.Plan {
			return nil, badReq(in.Action + " needs a plan item")
		}
		if !pending || planSuperseded(s, it) {
			return nil, stale("the plan is no longer pending")
		}
		if in.KeepApproving && in.Action == "approvePlan" {
			d.keepNext = true // only a go-ahead's approval message uses it
			defer func() { d.keepNext = false }()
		}
		if in.ApprovalChoice != nil {
			appr := planItemApproval(s, it)
			if in.Action != "approvePlan" || in.Choice != nil || appr == nil || *in.ApprovalChoice < 0 || *in.ApprovalChoice >= len(appr.Options) {
				return nil, &apiErr{http.StatusUnprocessableEntity, "bad_request", "approvalChoice goes with approvePlan and an index into request.approval.options"}
			}
			var qs []planQ
			var ans map[int]planAnswer
			if in.PlanAnswers != nil { // with a stop option they go to Claude after the refusal
				qs = planItemQuestions(s, it)
				var err error
				if ans, err = parsePlanAnswers(qs, in.PlanAnswers); err != nil {
					return nil, &apiErr{http.StatusUnprocessableEntity, "bad_request", err.Error()}
				}
			}
			changes := ""
			if !appr.Stop[*in.ApprovalChoice] {
				changes = in.Text // a stop option's text goes after the refusal, below
			}
			d.answerPlanApproval(s, it, appr, *in.ApprovalChoice, qs, ans, changes)
			if appr.Stop[*in.ApprovalChoice] && strings.TrimSpace(in.Text) != "" {
				a.send(s, in.Text)
			}
			break
		}
		// A choice that is the approval question's stop option ("Approve:
		// Stop" on an older client, or another PC) turns the plan down.
		stopChoice := false
		if in.Choice != nil && in.Action == "approvePlan" {
			if opts, _ := planChoices(planQuestion(s.conv, it)); *in.Choice >= 0 && *in.Choice < len(opts) {
				stopChoice = isApprovalStop(planItemApproval(s, it), opts[*in.Choice])
			}
		}
		if stopChoice {
			d.answerPlanWith(s, it, false, "", "")
			break
		}
		if in.PlanAnswers != nil {
			if in.Action != "approvePlan" {
				return nil, &apiErr{http.StatusUnprocessableEntity, "bad_request", "planAnswers go with approvePlan"}
			}
			qs := planItemQuestions(s, it)
			ans, err := parsePlanAnswers(qs, in.PlanAnswers)
			if err != nil {
				return nil, &apiErr{http.StatusUnprocessableEntity, "bad_request", err.Error()}
			}
			choice := ""
			if opts, _ := planChoices(planQuestion(s.conv, it)); in.Choice != nil && *in.Choice >= 0 && *in.Choice < len(opts) {
				choice = opts[*in.Choice] // another PC's approval option with answers (answerPlanApproval)
			}
			d.answerPlanMsg(s, it, true, planGoChanges(planGoFull(choice, qs, ans), in.Text))
			break
		}
		choice := ""
		if in.Choice != nil {
			opts, _ := planChoices(planQuestion(s.conv, it))
			if in.Action != "approvePlan" || *in.Choice < 0 || *in.Choice >= len(opts) {
				return nil, &apiErr{http.StatusUnprocessableEntity, "bad_request", fmt.Sprintf("choice %d is not one of the plan's %d choices", *in.Choice, len(opts))}
			}
			choice = opts[*in.Choice]
		}
		changes := ""
		if in.Action == "approvePlan" {
			changes = in.Text
		}
		d.answerPlanWith(s, it, in.Action == "approvePlan", choice, changes)
		if in.Action == "rejectPlan" && strings.TrimSpace(in.Text) != "" {
			a.send(s, in.Text)
		}
	case "answer":
		if !question {
			return nil, badReq("answer needs a question item")
		}
		if !pending {
			return nil, stale("the question is no longer pending")
		}
		answers := map[string]string{}
		for _, q := range protocol.ParseQuestions(it.Input) {
			labels := in.Answers[q.Question]
			if len(labels) == 0 {
				return nil, badReq("every question needs an answer: " + q.Question)
			}
			answers[q.Question] = strings.Join(labels, ", ")
		}
		d.answerQuestions(s, it, answers)
		if it.PermState == chat.PermPending {
			return nil, &apiErr{http.StatusConflict, "not_running", "the session's Claude process is not running"}
		}
	case "choice":
		if it.Kind != chat.Assistant || in.Index == nil {
			return nil, badReq("choice needs an assistant item seq and an index")
		}
		text, _ := chat.SplitSources(it.Text)
		if _, qs := multiChoiceQs(text); len(qs) > 0 {
			return nil, badReq("use answerQuestions to answer the numbered questions together")
		}
		_, opts, ok := parseChoices(text[strings.LastIndex(text, "\n")+1:])
		if !ok {
			return nil, badReq("this message has no choices")
		}
		if it != openSessionChoiceItem(s) {
			return nil, stale("the choices are no longer open")
		}
		if *in.Index < 0 || *in.Index >= len(opts) {
			return nil, badReq("index out of range")
		}
		d.pickChoice(s, it, choiceReply(*in.Index, opts[*in.Index]))
	case "answerQuestions":
		if it.Kind != chat.Assistant {
			return nil, badReq("answerQuestions needs a numbered assistant reply")
		}
		if it != openSessionChoiceItem(s) || !d.canAnswer(s) {
			return nil, stale("the numbered questions are no longer available to answer")
		}
		if s.shouldQueue() || d.blockAttachedEndSend(s) {
			return nil, &apiErr{http.StatusConflict, "blocked", "the session cannot take these answers right now"}
		}
		text, _ := chat.SplitSources(it.Text)
		_, qs := multiChoiceQs(text)
		if len(qs) == 0 {
			return nil, badReq("this message has no numbered answer card")
		}
		reply, err := parseNumberedQuestionAnswers(qs, in.PlanAnswers)
		if err != nil {
			return nil, badReq(err.Error())
		}
		if len(reply) > apiTextMax {
			return nil, &apiErr{http.StatusRequestEntityTooLarge, "too_large", "answers over 32 KiB"}
		}
		if !d.deliverTurn(s, reply, s.steerCodexMessage()) {
			return nil, &apiErr{http.StatusConflict, "send_failed", "the session could not send these answers"}
		}
		d.chatFor(s, []*chat.Item{it})
	case "rotate", "dismiss":
		if it.Kind != chat.Rotate {
			return nil, badReq(in.Action + " needs a rotate item")
		}
		if !pending {
			return nil, stale("the rotate card is no longer pending")
		}
		d.answerRotate(s, it, in.Action == "rotate")
	default:
		return nil, badReq("unknown action " + in.Action)
	}
	t := a.track(s)
	return map[string]any{"item": a.item(s, it, t.irev[it.Seq], openSessionChoiceItem(s))}, nil
}

func (a *phoneAPI) queueAction(s *deskSession, op string, in writeBody) (map[string]any, *apiErr) {
	if in.Index == nil {
		return nil, badReq("index and text are required")
	}
	i := *in.Index
	if i < 0 || i >= len(s.queue) || s.queue[i] != in.Text {
		return nil, stale("the queue changed")
	}
	if op == "delete" {
		s.queue = append(s.queue[:i:i], s.queue[i+1:]...)
		s.editRemoved(i)
		a.d.syncQueue(s)
	} else {
		if s.compacting || s.takeover || s.loading || s.terminal != nil && !s.running() {
			return nil, &apiErr{http.StatusConflict, "blocked", "the session can't take a message right now; it stays queued"}
		}
		a.d.sendQueuedNow(s, i)
	}
	return map[string]any{"queue": a.queueJSON(s)}, nil
}

func (a *phoneAPI) newSession(in writeBody) (map[string]any, *apiErr) {
	d := a.d
	if in.OpenTopic != nil {
		return a.openTopicWrite(in)
	}
	if in.Start != nil && d.topicMode() { // an older Quill Android: handoff start
		return nil, updateRequired()
	}
	ok := false
	for _, f := range a.knownFolders() {
		ok = ok || f["path"] == in.Folder
	}
	if !ok {
		return nil, badReq("folder must be one of /phone/folders")
	}
	settings, fail := d.phoneNewSessionOptions(in)
	if fail != nil {
		return nil, fail
	}
	if in.Start != nil {
		if fail := a.checkStart(in.Start); fail != nil {
			return nil, fail
		}
	}
	ns := d.addSessionWithBackend(in.Folder, settings.Model, settings.Mode, false, settings.Codex)
	d.addTab(ns.id)
	if in.Start != nil {
		a.applyStart(ns, in.Start)
	}
	_, group := a.sessionIDs()
	return map[string]any{"session": a.session(ns.id, firstNonEmpty(group[ns.id], "Open"))}, nil
}

func (d *desk) phoneNewSessionOptions(in writeBody) (topicSessionSettings, *apiErr) {
	models, modes := modelChoices, modeChoices
	model, mode := in.Model, firstNonEmpty(in.Mode, "default")
	switch in.Backend {
	case "", "online":
	case "codex":
		models, modes = []string{"default"}, []string{"default"}
	case "local", "direct-local":
		models, modes = d.directLocalModelList(), directLocalModes
		model = newSessionLocalRoute(model)
		if in.Backend == "local" && mode == "acceptEdits" {
			mode = "default"
		}
	default:
		return topicSessionSettings{}, badReq("backend must be online, codex, or direct-local")
	}
	if model == "" {
		model = models[0]
	}
	if !slices.Contains(models, model) {
		return topicSessionSettings{}, badReq("unknown model " + model)
	}
	if !slices.Contains(modes, mode) {
		return topicSessionSettings{}, badReq("unknown mode " + mode)
	}
	_, preset := d.localPreset(model)
	return topicSessionSettings{Model: model, Mode: mode, Codex: in.Backend == "codex", Preset: preset}, nil
}
