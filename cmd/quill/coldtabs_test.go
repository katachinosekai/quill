package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func setColdTabPrefs(t *testing.T, d *desk, ids []string, last string) {
	t.Helper()
	b, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	d.saveOrgQuiet()
	d.app.Preferences().SetString("tabs", string(b))
	d.app.Preferences().SetString("lastTab", last)
	d.loadTabs()
}

func TestColdStartupRestoresOpenTopicsInOrder(t *testing.T) {
	h := newHarness(t)
	topicKmem(t, h)
	d := h.d
	h.ui(func() {
		d.org.Kmem["old-alpha"] = "alpha"
		d.org.Kmem["old-beta"] = "beta"
		d.org.Kmem["duplicate-alpha"] = "alpha"
		d.org.Kmem["ended"] = "outdated"
		d.org.Kmem["hidden"] = "assistant"
		d.org.Kmem["closed"] = "closed-topic"
		d.org.Ended = map[string]bool{"ended": true}
		d.org.Hidden["hidden"] = true
		d.org.TopicSessions = map[string]topicSessionSettings{"beta": {Model: "haiku", Mode: "default", Cwd: h.proj}}
		d.app.Preferences().SetStringList(topicsAtQuitKey, []string{"closed-topic", "outdated"})
		setColdTabPrefs(t, d, []string{"old-alpha", editsID, "old-beta", "duplicate-alpha", "ended", "hidden", remotePrefix + "other"}, "old-beta")
	})
	ready := d.prepareColdTabs()
	h.ui(func() { d.finishStartupTabs(nil, ready) })
	h.eventually("the two fresh topic processes start", func() bool {
		return len(d.tabs) == 3 && d.sessions[d.tabs[0]].running() && d.sessions[d.tabs[2]].running()
	})
	h.ui(func() {
		a, b := d.sessions[d.tabs[0]], d.sessions[d.tabs[2]]
		if d.tabs[1] != editsID || d.org.Kmem[a.id] != "alpha" || d.org.Kmem[b.id] != "beta" || d.current != b {
			t.Fatalf("open tabs and their focus: tabs=%v focus=%v", d.tabs, d.current)
		}
		if b.model != "haiku" || b.cwd != h.proj {
			t.Fatalf("configured topic settings: model=%q cwd=%q", b.model, b.cwd)
		}
		for _, s := range []*deskSession{a, b} {
			if opts := s.proc.Options(); opts.Resume != "" || opts.SessionID != s.id {
				t.Fatalf("cold restore did not start a fresh %s session", d.org.Kmem[s.id])
			}
		}
		d.loadOrg()
		d.loadTabs()
		if !slices.Equal(d.tabs, []string{a.id, editsID, b.id}) || !d.org.TabTopics["alpha"] || !d.org.TabTopics["beta"] || d.app.Preferences().String("lastTab") != b.id {
			t.Fatalf("durable order, topic links and focus: tabs=%v topics=%v", d.tabs, d.org.TabTopics)
		}
	})
}

func TestColdStartupKeepsTopicAfterLaunchFailure(t *testing.T) {
	h := newHarness(t)
	topicKmem(t, h)
	d := h.d
	claude := d.cfg.ClaudeBin
	h.ui(func() {
		d.cfg.ClaudeBin = filepath.Join(t.TempDir(), "unavailable-claude")
		d.org.Kmem["old"] = "alpha"
		d.org.TopicSessions = map[string]topicSessionSettings{"alpha": {Cwd: h.proj}}
		setColdTabPrefs(t, d, []string{"old"}, "old")
	})
	ready := d.prepareColdTabs()
	var s *deskSession
	h.ui(func() {
		d.finishStartupTabs(nil, ready)
		s = d.current
		if s == nil || s.id == "old" || s.running() || !s.pickPending || !strings.Contains(sentText(s), "Could not start the topic session") {
			t.Fatalf("failed startup must leave a usable tab: tabs=%v current=%v", d.tabs, s)
		}
		d.loadOrg()
		d.loadTabs()
		if !slices.Equal(d.tabs, []string{s.id}) || d.org.Kmem[s.id] != "alpha" || !d.org.TabTopics["alpha"] {
			t.Fatal("failed launch did not persist the pending topic membership")
		}
		d.cfg.ClaudeBin = claude
		d.pickTopic(s, topicInfo{Slug: "alpha", Title: "Alpha"}, false)
	})
	h.eventually("the topic can start in the same tab", func() bool { return s.running() && !s.pickPending })
}

func TestColdStartupSkipsUnknownOwnershipAndDoesNotReopenClosedTab(t *testing.T) {
	h := newHarness(t)
	extKmem(t, h, `"sessions"`, extLive)
	d := h.d
	h.ui(func() {
		d.org.Kmem["old"] = "alpha"
		setColdTabPrefs(t, d, []string{"old"}, editsID)
	})
	ready := d.prepareColdTabs()
	h.ui(func() {
		d.finishStartupTabs(nil, ready)
		s := d.current
		if len(d.tabs) != 1 || s == nil || s.id == editsID || s.running() || !s.pickPending || !strings.Contains(sentText(s), "already live outside") {
			t.Fatalf("an external owner prevents another launch and the closed transcript stays closed: %v", d.tabs)
		}
		d.closeTab(s.id)
		d.current = nil
		d.reopenLastTab()
		if d.current != nil || len(d.tabs) != 0 {
			t.Fatal("the last closed tab must stay closed")
		}
	})
}

func TestStartupTabsPreservesLiveRestoreIDs(t *testing.T) {
	h := newHarness(t)
	d := h.d
	h.ui(func() {
		d.org.Kmem["handed-over"] = "alpha"
		d.rememberTabTopic("alpha")
		setColdTabPrefs(t, d, []string{"handed-over"}, "handed-over")
		d.finishStartupTabs(&restoreState{
			Session: "handed-over",
			Meta:    map[string]sessMeta{"handed-over": {Codex: true, Cwd: h.proj}},
		}, coldTabReadiness{})
		if !slices.Equal(d.tabs, []string{"handed-over"}) || d.current == nil || d.current.id != "handed-over" || !d.current.codex {
			t.Fatal("live restore keeps the existing provider session and tab ID")
		}
	})
}
