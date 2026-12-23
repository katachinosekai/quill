package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/katachinosekai/quill/internal/codex"
	"github.com/katachinosekai/quill/internal/session"
)

const attachedEndSendBlocked = "The session is ending and cannot accept a new message."

func (s *deskSession) stoppingForAttachedEnd() bool {
	if s == nil || !s.stopping {
		return false
	}
	h := s.agentHandoff
	return h != nil && h.attachedSource != nil && h.endPlace != nil
}

func (d *desk) blockAttachedEndSend(s *deskSession) bool {
	if !s.stoppingForAttachedEnd() {
		return false
	}
	d.notify(s, attachedEndSendBlocked)
	return true
}

func checkpointSourceIdle(s *deskSession) bool {
	return !s.stopping && !s.conv.Busy && (!s.running() || !s.proc.Busy()) && len(s.conv.PendingPermissions()) == 0
}

func attachedCodexSource(s *deskSession) *session.Process {
	if s == nil || !s.codex || s.remote != nil {
		return nil
	}
	if opts, ok := s.runningCodexOptions(); ok && len(opts.KmemCommand) != 0 && validKmemName(opts.KmemTopic) {
		return s.proc
	}
	return nil
}

func (d *desk) beginAttachedCodexHandoff(s *deskSession, h *agentHandoff) bool {
	h.attachedSource = attachedCodexSource(s)
	if h.attachedSource == nil {
		return false
	}
	if reason := sessionRestartBlocker(s); reason != "" {
		d.notify(s, "kmem handoff needs "+reason+".")
		return true
	}
	d.handoffAgent(s, h)
	return true
}

func (d *desk) verifyAttachedCodexHandoff(s *deskSession, h *agentHandoff, brief string) {
	p := h.attachedSource
	opts, _ := s.runningCodexOptions()
	if s.proc != p || !checkpointSourceIdle(s) || opts.KmemTopic != h.name || opts.SessionID != s.id {
		d.failAgentHandoff(s, h, errors.New("the attached Codex session changed during the handoff"))
		return
	}
	go func() {
		saved, err := d.saveAttachedCodexHandoff(p, opts.SessionID, h.name, brief)
		d.do(func() {
			if d.sessions[s.id] != s || s.agentHandoff != h {
				return
			}
			if err != nil {
				d.failAgentHandoff(s, h, err)
				return
			}
			if s.proc != p || !s.running() || !checkpointSourceIdle(s) || s.codexWorkers || s.conv.Background() != 0 ||
				d.kmemTopicFor(s) != h.name || d.runningKmemOwner(h.name, s) != nil {
				d.failAgentHandoff(s, h, errors.New("the attached Codex session changed while kmem was checking it"))
				return
			}
			switch {
			case h.restart:
				d.replaceSessionProcess(s, h, saved)
			case h.clear:
				s.agentHandoff = nil
				d.newCodexSessionIn(s.cwd)
				d.flushQueue(s)
			case h.endPlace != nil:
				if len(s.queue) != 0 {
					d.failAgentHandoff(s, h, errors.New("a new message is queued for the source session"))
					return
				}
				d.stopThen(s, func() {
					if d.sessions[s.id] != s || s.agentHandoff != h {
						return
					}
					if s.running() {
						s.stopping = false
						d.failAgentHandoff(s, h, errors.New("the source agent could not stop"))
						return
					}
					s.agentHandoff = nil
					d.finishKmemEnd(s, h.name, *h.endPlace)
				})
			}
		})
	}()
}

func (d *desk) checkAttachedHandoffCapabilities() error {
	for _, capability := range []string{endCheckFeature, "handoff-checkpoint"} {
		if !d.kmemHasFeature(capability) {
			return fmt.Errorf("installed kmem does not support %s", capability)
		}
	}
	return nil
}

func (d *desk) saveAttachedCodexHandoff(p *session.Process, tabID, name, brief string) (string, error) {
	if err := d.checkAttachedHandoffCapabilities(); err != nil {
		return "", err
	}
	nativeThread, err := attachedCodexThread(p, name)
	if err != nil {
		return "", err
	}
	if err := d.checkAttachedCodexHandoff(name, nativeThread, p.PID(), false); err != nil {
		return "", err
	}
	// A compatible installation may retain scoped claims from another Quill
	// build. Installations without scoped bookkeeping still check the topic actor.
	if d.kmemHasFeature("scoped-task-bookkeeping") {
		if err := d.checkAttachedCodexHandoff(codex.KmemTaskActor(tabID), nativeThread, 0, true); err != nil {
			return "", err
		}
	}
	state := strings.Join(strings.Fields(brief), " ")
	for len(state) > 4000 {
		_, width := utf8.DecodeLastRuneInString(state)
		state = state[:len(state)-width]
	}
	if state == "" {
		return "", errors.New("Codex did not return a handoff brief")
	}
	out, err := d.runKmem("kmem", "--as", name, "handoff", "checkpoint", name, "--", state)
	if err != nil {
		return "", kmemError(out, err)
	}
	var saved struct {
		Name, Text string
		Snapshot   *struct{ States []string }
	}
	if !d.kmemJSON(&saved, "handoff", "get", name) || saved.Name != name || saved.Snapshot == nil ||
		!slices.Contains(saved.Snapshot.States, "Session checkpoint: "+state) {
		return "", errors.New("kmem did not return the saved handoff checkpoint")
	}
	return saved.Text, nil
}

func attachedCodexThread(p *session.Process, topic string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	raw, err := p.Control(ctx, map[string]any{"subtype": "kmem_identity"})
	var identity codex.KmemIdentity
	if err == nil && json.Unmarshal(raw, &identity) == nil && identity.Topic == topic && sessionIDRe.MatchString(identity.Thread) {
		return identity.Thread, nil
	}
	// A live Desktop reload can retain an older bridge. Its read-only hook
	// inspection also reports the native thread from that same process.
	if err != nil && ctx.Err() == nil {
		var status codex.KmemHookStatus
		raw, err = p.Control(ctx, map[string]any{"subtype": "kmem_hooks"})
		if err == nil && json.Unmarshal(raw, &status) == nil && sessionIDRe.MatchString(status.Thread) {
			return status.Thread, nil
		}
	}
	return "", errors.New("the running bridge could not identify its attached kmem thread")
}

func (d *desk) checkAttachedCodexHandoff(actor, nativeThread string, pid int, claimsOnly bool) error {
	result, problem := d.endCheck(actor, nativeThread, pid)
	if problem != "" {
		return fmt.Errorf("kmem could not check the source session: %s", problem)
	}
	if result.Name != actor || result.Session != nativeThread {
		return errors.New("kmem checked a different session")
	}
	blockers := slices.DeleteFunc(result.Blockers, func(b endBlocker) bool {
		if claimsOnly {
			return b.Kind != "claim"
		}
		// The attached handoff supplies the continuation state. Operational
		// blockers still require kmem's normal resolution.
		return b.Kind == "snapshot" || b.Kind == "status"
	})
	if len(blockers) != 0 {
		return fmt.Errorf("resolve these before saving the handoff: %s", blockerList(blockers, ", "))
	}
	return nil
}
