package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/katachinosekai/quill/internal/codex"
	"github.com/katachinosekai/quill/internal/session"
)

func TestAttachedCodexEndRejectsNewMessagesDuringStop(t *testing.T) {
	h := newHarness(t)
	h.ui(func() {
		d := h.d
		s := d.addSessionWithBackend(h.proj, "default", "default", true, true)
		const topic = "ending-source"
		d.org.Kmem[s.id] = topic
		place := placeArchive
		s.agentHandoff = &agentHandoff{endPlace: &place, attachedSource: &session.Process{}}
		phone := &phoneAPI{d: d}
		now := time.Now()
		queued := d.routePeerMessage(operatorMessageRequest{To: topic, Text: "earlier peer message"}, now)
		if queued.Status != "queued" {
			t.Fatalf("peer message before stop = %+v", queued)
		}

		// Hold the exact UI state between stopThen scheduling the process
		// stop and the completion callback, independent of subprocess timing.
		s.stopping = true
		const draft = "keep this draft"
		assertDraft := func(send func(string), readDraft func() string) {
			t.Helper()
			send(draft)
			if readDraft() != draft || len(s.queue) != 0 {
				t.Fatalf("draft after send = %q, queue = %q", readDraft(), s.queue)
			}
		}
		d.input.SetText(draft)
		assertDraft(d.send, func() string { return d.input.Text })
		assertDraft(d.sendNow, func() string { return d.input.Text })
		d.setSplit(2)
		p := d.paneFor(s)
		p.input.SetText(draft)
		assertDraft(func(text string) { d.sendFromPane(p, text) }, func() string { return p.input.Text })
		assertDraft(func(text string) { d.sendNowFromPane(p, text) }, func() string { return p.input.Text })

		if reply, fail := phone.send(s, "phone message"); reply != nil || fail == nil ||
			fail.status != http.StatusConflict || fail.msg != attachedEndSendBlocked {
			t.Fatalf("phone send during stop = %v, %+v", reply, fail)
		}
		for _, request := range []operatorMessageRequest{
			{To: topic, Text: "late named message"},
			{To: "id:" + s.id, Text: "late direct message"},
			{Op: "replace", ID: queued.ID, Text: "late replacement"},
		} {
			if reply := d.routePeerMessage(request, now); reply.Error != attachedEndSendBlocked || reply.ID != "" {
				t.Fatalf("peer send during stop = %+v", reply)
			}
		}
		pending := d.loadPeerMessages(now).Pending
		if len(pending) != 1 || pending[0].ID != queued.ID || pending[0].Text != "earlier peer message" {
			t.Fatalf("peer pool after stop began = %+v", pending)
		}
		if len(s.queue) != 0 || !hasNotice(s, attachedEndSendBlocked) {
			t.Fatalf("queue = %q, blocked notice = %v", s.queue, hasNotice(s, attachedEndSendBlocked))
		}

		s.stopping = false
		if reply, fail := phone.send(s, "phone message"); fail != nil || reply["queued"] != true ||
			len(s.queue) != 1 || s.queue[0] != "phone message" {
			t.Fatalf("phone send during verification = %v, %+v (queue %q)", reply, fail, s.queue)
		}
	})
}

func TestAttachedCodexClearChecksClaimsAndKeepsSource(t *testing.T) {
	for _, tc := range []struct {
		name              string
		scoped            bool
		missingCheckpoint bool
	}{{name: "scoped claims", scoped: true}, {name: "topic claims"}, {name: "missing checkpoint", missingCheckpoint: true}} {
		t.Run(tc.name, func(t *testing.T) { testAttachedCodexClearChecksClaims(t, tc.scoped, tc.missingCheckpoint) })
	}
}

func testAttachedCodexClearChecksClaims(t *testing.T, scoped, missingCheckpoint bool) {
	t.Helper()
	h := newHarness(t)
	d := h.d
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUILL_CODEX_BIN", self)
	t.Setenv("QUILL_HANDOFF_FAKE", "1")
	t.Setenv("QUILL_TEST_OPERATOR_KMEM_BRIEF", "1")
	d.cfg.CodexRoot = t.TempDir()
	d.kmemOff = false

	const topic = "clear-fixture"
	var blocked, saved, handoffRequested atomic.Bool
	blocked.Store(true)
	var actor string
	d.kmemRun = func(_ string, args ...string) (string, error) {
		switch {
		case strings.Join(args, " ") == "version --json":
			if missingCheckpoint {
				return `{"api":1,"kmem":"1.15.1","features":["end-check"]}`, nil
			}
			if scoped {
				return `{"api":1,"kmem":"1.15.6","features":["end-check","scoped-task-bookkeeping","handoff-checkpoint"]}`, nil
			}
			return `{"api":1,"kmem":"1.15.6","features":["end-check","handoff-checkpoint"]}`, nil
		case len(args) >= 6 && args[2] == "end-check" && (args[1] == topic || scoped && args[1] == actor):
			result := endCheckResult{API: kmemAPI, Name: args[1], Session: args[4], OK: true}
			if (scoped && args[1] == actor || !scoped && args[1] == topic) && blocked.Load() {
				result.OK = false
				result.Blockers = []endBlocker{{Kind: "claim", ID: "t123abc", Need: "checkpoint or release"}}
			}
			data, _ := json.Marshal(result)
			return string(data), nil
		case len(args) == 7 && args[1] == topic && args[2] == "handoff" && args[3] == "checkpoint":
			saved.Store(true)
			return "saved", nil
		case strings.Join(args, " ") == "handoff get "+topic:
			handoffRequested.Store(true)
			return "Previous handoff", nil
		case strings.Join(args, " ") == "handoff get "+topic+" --json" && saved.Load():
			return `{"api":1,"name":"clear-fixture","text":"Saved handoff","snapshot":{"states":["Older state","Session checkpoint: Goal: finish the current work. Next: verify the result."]}}`, nil
		}
		return "", fmt.Errorf("unexpected kmem fixture call: %q", args)
	}
	d.kmemVer.reset()

	var s *deskSession
	var p *session.Process
	h.ui(func() {
		s = d.addSessionWithBackend(h.proj, "default", "default", true, true)
		actor = codex.KmemTaskActor(s.id)
		d.org.Kmem[s.id] = topic
		d.sendTo(s, "Keep this history")
	})
	h.eventually("Codex is idle", func() bool { return s.running() && sessionRestartBlocker(s) == "" })
	h.ui(func() {
		p = s.proc
		d.clearSession(s)
	})
	if missingCheckpoint {
		h.eventually("unsupported clear leaves the source intact", func() bool {
			return s.agentHandoff == nil && hasNotice(s, "installed kmem does not support handoff-checkpoint")
		})
		h.ui(func() {
			if s.proc != p || !s.running() || len(d.tabs) != 1 || saved.Load() || handoffRequested.Load() {
				t.Fatal("unsupported clear started a handoff or changed the source")
			}
		})
		return
	}
	h.eventually("claim blocks clear", func() bool {
		return s.agentHandoff == nil && hasNotice(s, "claim t123abc")
	})
	h.ui(func() {
		if s.proc != p || !s.running() || len(d.tabs) != 1 || saved.Load() {
			t.Fatal("blocked clear changed the source or opened a new tab")
		}
		blocked.Store(false)
		d.clearSession(s)
	})
	h.eventually("clear opens a blank tab after a verified checkpoint", func() bool {
		return s.agentHandoff == nil && len(d.tabs) == 2 && saved.Load()
	})
	h.ui(func() {
		if s.proc != p || !s.running() || d.org.Kmem[s.id] != topic {
			t.Fatal("clear changed the process or claim owner of its source tab")
		}
		d.closeSessionTab(s.id)
		if len(d.tabs) != 1 || !s.running() {
			t.Fatal("ordinary close should hide the tab and keep its source running")
		}
	})
}
