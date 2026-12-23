package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/localagent"
	"github.com/katachinosekai/quill/internal/localserver"
	"github.com/katachinosekai/quill/internal/session"
)

type legacyLocalMigration struct {
	sourceModel string
	topic       string
	cwd         string
	target      localserver.Config
	proc        *session.Process
	checkpoint  string
	approved    bool
	reservation *agentHandoff
}

func (d *desk) legacyLocalMigrationTarget(s *deskSession) (*legacyLocalMigration, error) {
	if s == nil || d.sessions[s.id] != s || !slices.Contains(d.tabs, s.id) || s.remote != nil || s.codex ||
		isHiddenSession(s) || s.terminal != nil || s.rcOn || s.rcUpdating {
		return nil, errors.New("open the original Attended session on this Desktop")
	}
	if session.DirectLocalModel(s.model) || session.LocalModel(s.model) == "" {
		return nil, errors.New("the original local endpoint and model must be known")
	}
	topic := d.org.Kmem[s.id]
	if !validKmemName(topic) || d.org.Ended[s.id] {
		return nil, errors.New("the original tab must own a named kmem topic")
	}
	if d.topicOwner(topic, s) != nil {
		return nil, errors.New("another session owns this topic")
	}
	if _, ok := d.topicExternal(topic); ok {
		return nil, errors.New("the topic is live outside this Desktop")
	}
	if !filepath.IsAbs(s.cwd) || d.cfg.DirectLocalRoot == "" {
		return nil, errors.New("the source folder and Direct local session directory must be available")
	}
	target := localserver.Config{URL: session.LocalBaseURL(s.model), Model: session.LocalModel(s.model), APIKey: session.LocalAPIKey(s.model)}
	if err := localserver.Validate(target); err != nil {
		return nil, fmt.Errorf("check the local endpoint in Settings → Setup → Local models: %w", err)
	}
	return &legacyLocalMigration{sourceModel: s.model, topic: topic, cwd: s.cwd, target: target, proc: s.proc}, nil
}

func (d *desk) showLegacyLocalMigration(s *deskSession) {
	if s != nil && s.localMigration != nil {
		m := s.localMigration
		if m.approved && m.reservation == nil {
			dialog.ShowConfirm("Cancel the pending migration?", "The original tab will continue handling its own work.", func(ok bool) {
				if ok && s.localMigration == m && m.reservation == nil {
					s.localMigration = nil
					d.notify(s, "Direct local migration cancelled.")
				}
			}, d.win)
		}
		return
	}
	m, err := d.legacyLocalMigrationTarget(s)
	if err != nil {
		dialog.ShowError(err, d.win)
		return
	}
	d.openLegacyLocalMigrationReview(s, m)
}

func (d *desk) openLegacyLocalMigrationReview(s *deskSession, m *legacyLocalMigration) {
	s.localMigration = m
	go func() {
		// Read only the snapshot's saved state fields. Handoff text may also
		// include linked live records, and the transcript stays with the source.
		checkpoint := d.loadRecoveryCheckpoint(m.topic, time.Now())
		d.do(func() {
			if s.localMigration != m || !d.validLegacyLocalMigration(s, m) {
				d.failLegacyLocalMigration(s, m, errors.New("the original session or destination changed"))
				return
			}
			reviewed := widget.NewMultiLineEntry()
			reviewed.SetMinRowsVisible(6)
			reviewed.SetPlaceHolder("Optional goal, completed work, and next step")
			reviewed.SetText(clip(checkpoint, 8000))
			destination := wrapLabel(fmt.Sprintf("Topic %s\nModel %s\nCurrently configured destination %s\nFolder %s", m.topic, m.target.Model, m.target.URL, m.cwd))
			explanation := wrapLabel("Quill will wait for the original tab and its message queue to finish, then check the topic’s ownership and task claims. Review or clear the checkpoint below. It becomes a draft for you to send manually in Direct local.")
			if s.restartPending {
				explanation.SetText(explanation.Text + " This replaces the waiting legacy restart.")
			}
			form := dialog.NewForm("Migrate to Direct local", "Migrate when idle", "Cancel", []*widget.FormItem{
				widget.NewFormItem("", destination),
				widget.NewFormItem("", explanation),
				widget.NewFormItem("Checkpoint draft", reviewed),
			}, func(ok bool) {
				if s.localMigration != m || m.approved {
					return
				}
				if !ok {
					s.localMigration = nil
					return
				}
				d.approveLegacyLocalMigration(s, m, reviewed.Text)
			}, d.win)
			form.Resize(fyne.NewSize(600, 480))
			form.Show()
		})
	}()
}

func (d *desk) approveLegacyLocalMigration(s *deskSession, m *legacyLocalMigration, reviewed string) {
	if s.localMigration != m || m.approved {
		return
	}
	if !d.validLegacyLocalMigration(s, m) {
		d.failLegacyLocalMigration(s, m, errors.New("the original session or destination changed"))
		return
	}
	if len(reviewed)+len(m.topic)+len("Historical checkpoint for :\n\n") > apiTextMax {
		d.failLegacyLocalMigration(s, m, errors.New("the checkpoint draft must fit in a single message"))
		return
	}
	m.approved = true
	m.checkpoint = strings.TrimSpace(reviewed)
	if s.restartPending && !s.restartActive && !s.restarting && s.agentHandoff == nil {
		s.restartPending = false
	}
	if sessionRestartBlocker(s) != "" || s.restartPending {
		d.notify(s, "Direct local migration will wait for the original tab to become idle.")
	}
	d.pollLegacyLocalMigration(s, m)
}

func (d *desk) validLegacyLocalMigration(s *deskSession, m *legacyLocalMigration) bool {
	target, err := d.legacyLocalMigrationTarget(s)
	return err == nil && target.sourceModel == m.sourceModel && target.topic == m.topic &&
		target.cwd == m.cwd && target.proc == m.proc && target.target.URL == m.target.URL &&
		target.target.Model == m.target.Model && target.target.APIKey == m.target.APIKey
}

func (d *desk) pollLegacyLocalMigrations() {
	for _, s := range d.sessions {
		if m := s.localMigration; m != nil && m.approved && m.reservation == nil {
			d.pollLegacyLocalMigration(s, m)
		}
	}
}

func (d *desk) pollLegacyLocalMigration(s *deskSession, m *legacyLocalMigration) {
	if !d.validLegacyLocalMigration(s, m) {
		d.failLegacyLocalMigration(s, m, errors.New("the original session or destination changed"))
		return
	}
	if s.restartPending || sessionRestartBlocker(s) != "" {
		return
	}
	// Reserve the idle source while kmem checks it. Any new work reaching the
	// usual send paths queues on the original and aborts the transfer below.
	m.reservation = &agentHandoff{phase: handoffVerifying, name: m.topic}
	s.agentHandoff = m.reservation
	id, pid := s.id, 0
	if s.running() {
		pid = s.proc.PID()
	}
	go func() {
		err := d.checkLegacyLocalMigration(m.topic, id, pid)
		d.do(func() {
			if s.localMigration != m || s.agentHandoff != m.reservation {
				return
			}
			if err != nil {
				d.failLegacyLocalMigration(s, m, err)
				return
			}
			s.agentHandoff = nil
			blocker := sessionRestartBlocker(s)
			s.agentHandoff = m.reservation
			if !d.validLegacyLocalMigration(s, m) || blocker != "" || s.restartPending {
				d.failLegacyLocalMigration(s, m, errors.New("the original session changed while kmem checked it"))
				return
			}
			d.moveLegacyLocalMigration(s, m)
		})
	}()
}

func (d *desk) checkLegacyLocalMigration(topic, id string, pid int) error {
	if !d.kmemHasFeature(endCheckFeature) || !d.kmemHasFeature(extSessionsFeature) {
		return errors.New("installed kmem must support end-check and live session checks")
	}
	r, problem := d.endCheck(topic, id, pid)
	if problem != "" {
		return fmt.Errorf("kmem could not verify the original session: %s", problem)
	}
	if r.Name != topic || strings.TrimPrefix(r.Session, "cs:") != id {
		return errors.New("kmem checked a different topic or session")
	}
	if !r.OK || len(r.Blockers) != 0 {
		return fmt.Errorf("resolve the kmem blockers before migrating: %s", blockerList(r.Blockers, ", "))
	}
	var result struct{ Tasks []kmemTask }
	if !d.kmemJSON(&result, "task", "list") {
		return errors.New("kmem could not check the original topic's task claims")
	}
	for _, task := range result.Tasks {
		if task.Status == "claimed" && task.Owner != nil && (*task.Owner == topic || topicForName(*task.Owner) == topic) {
			return fmt.Errorf("release or transfer the original topic's task claim %s before migrating", task.ID)
		}
	}
	live, ok := d.readExtSessions()
	if !ok {
		return errors.New("kmem could not verify live topic ownership")
	}
	for _, other := range live {
		if (other.Name == topic || topicForName(other.Name) == topic) && strings.TrimPrefix(other.ID, "cs:") != id {
			return errors.New("kmem reports another live session for this topic")
		}
	}
	return nil
}

func (d *desk) moveLegacyLocalMigration(s *deskSession, m *legacyLocalMigration) {
	if dir, err := os.Stat(m.cwd); err != nil || !dir.IsDir() {
		d.failLegacyLocalMigration(s, m, errors.New("the original working folder is unavailable"))
		return
	}
	nextID, route := session.NewUUID(), directLocalRoute(m.sourceModel)
	log, history, err := d.directLocalFiles(nextID)
	staged := ""
	if err == nil {
		// Pin the approved destination before stopping the source. The new
		// record has only routing metadata. Keep it outside the scanner's
		// JSONL glob until the transfer commits.
		staged = log + ".pending"
		var file *os.File
		file, err = openDirectLocalTranscript(directLocalLaunch{
			Route: route, Transcript: staged,
			Engine: localagent.Options{Endpoint: m.target.URL, Cwd: m.cwd, HistoryPath: history},
		})
		if err == nil {
			err = file.Close()
		}
	}
	if err != nil {
		if staged != "" {
			_ = os.Remove(staged)
		}
		d.failLegacyLocalMigration(s, m, fmt.Errorf("could not prepare the Direct local tab: %w", err))
		return
	}
	d.stopThen(s, func() {
		if s.localMigration != m || s.agentHandoff != m.reservation || s.running() ||
			len(s.queue) != 0 || s.qedit != nil || !d.validLegacyLocalMigration(s, m) {
			_ = os.Remove(staged)
			s.stopping = false
			d.failLegacyLocalMigration(s, m, errors.New("the original session could not stop cleanly or received new work"))
			return
		}
		s.stopping = false
		if err := os.Rename(staged, log); err != nil {
			_ = os.Remove(staged)
			d.failLegacyLocalMigration(s, m, fmt.Errorf("could not publish the Direct local tab: %w", err))
			return
		}
		s.agentHandoff, s.localMigration = nil, nil
		mode := "default"
		if s.mode == "plan" {
			mode = "plan"
		}
		title, _, _ := d.rowText(s.id)
		if s == d.current || d.paneFor(s) != nil {
			d.strip.keepDraft(s.id, d.boxDraft(s, d.inputFor(s)))
		}
		next := d.addSessionWithID(nextID, m.cwd, route, mode, false, false)
		if m.checkpoint != "" {
			d.strip.keepDraft(next.id, "Historical checkpoint for "+m.topic+":\n\n"+m.checkpoint)
		}
		delete(d.org.Kmem, s.id)
		d.org.Kmem[next.id] = m.topic
		if d.org.TopicSessions == nil {
			d.org.TopicSessions = map[string]topicSessionSettings{}
		}
		_, preset := d.localPreset(route)
		d.org.TopicSessions[m.topic] = topicSessionSettings{Model: route, Mode: mode, Cwd: m.cwd, Preset: preset}
		d.replaceTabSession(s, next, title)
		d.notify(next, "Direct local context is ready. The original conversation is still in history.")
		d.trySwap()
	})
}

func (d *desk) failLegacyLocalMigration(s *deskSession, m *legacyLocalMigration, err error) {
	if s.localMigration != m {
		return
	}
	if m.reservation != nil && s.agentHandoff == m.reservation {
		s.agentHandoff = nil
	}
	s.localMigration = nil
	d.notify(s, "Direct local migration stopped: "+err.Error())
	if s.running() {
		d.flushQueue(s)
	}
	d.trySwap()
}
