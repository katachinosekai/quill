package main

import (
	"slices"

	"github.com/katachinosekai/quill/internal/live"
	"github.com/katachinosekai/quill/internal/transcript"
)

func (d *desk) rememberTabTopic(slug string) {
	if d.org.TabTopics == nil {
		d.org.TabTopics = map[string]bool{}
	}
	d.org.TabTopics[slug] = true
}

func (d *desk) tabTopicCandidate(id string) string {
	slug := d.org.Kmem[id]
	if !validKmemName(slug) || slug == "kmem" || slug == "codex-"+id || isCodexAssistant(slug) ||
		slug == quillOpName && d.quillWindowOwnsTopic() {
		return ""
	}
	return slug
}

func (d *desk) knownTabTopic(slug string) bool {
	_, known := cachedTopic(slug)
	_, configured := d.org.TopicSessions[slug]
	return known || configured || d.org.TabTopics[slug] || d.org.CodexTopics[slug] != ""
}

type coldTabReadiness struct {
	blocked     string
	keepUnknown bool
}

// prepareColdTabs loads the information needed to identify legacy topic tabs
// and avoid starting a second coordinator for a topic held outside Quill.
// It runs off the UI thread after the first transcript scan.
func (d *desk) prepareColdTabs() coldTabReadiness {
	var hasTopics, unknown bool
	d.doWait(func() {
		for _, id := range d.tabs {
			if !slices.Contains(d.startupTabs, id) || d.org.Ended[id] || d.hiddenID(id, "") || d.infos[id].Entrypoint == transcript.DirectLocalEntrypoint || d.legacyTranscriptRoute(id, d.infos[id]) != "" {
				continue
			}
			if slug := d.tabTopicCandidate(id); slug != "" {
				hasTopics = true
				unknown = unknown || !d.knownTabTopic(slug)
			}
		}
	})
	if !hasTopics {
		return coldTabReadiness{}
	}
	if !d.kmemMemory() {
		return coldTabReadiness{blocked: "kmem memory is unavailable", keepUnknown: unknown}
	}
	var ready coldTabReadiness
	if unknown {
		_, err := d.readTopics()
		ready.keepUnknown = err != nil
	}
	if _, ok := d.readExtSessions(); !ok {
		ready.blocked = "Quill could not check whether the topic is running elsewhere"
	}
	return ready
}

func (d *desk) finishStartupTabs(st *restoreState, ready coldTabReadiness) {
	if st != nil {
		d.applyRestore(st)
	} else {
		d.restoreColdTabs(ready)
	}
	if ready.keepUnknown {
		d.pruneStaleTabsExcept(func(id string) bool { return d.tabTopicCandidate(id) != "" })
	} else {
		d.pruneStaleTabs()
	}
	d.startupTabs = nil
	d.reopenLastTab()
}

// restoreColdTabs replaces open topic tabs in place, before the stale-tab
// pass drops IDs that have no transcript. The existing tabs preference is
// still the sole list of open tabs. Each replacement's topic link is saved
// before its new ID is published, so a failed launch can be retried from
// its topic picker and a later process can recover it again.
func (d *desk) restoreColdTabs(ready coldTabReadiness) {
	type launch struct {
		s          *deskSession
		topic      topicInfo
		term       live.Process
		settings   topicSessionSettings
		configured bool
	}
	var launches []launch
	keep := make([]string, 0, len(d.tabs))
	seen := map[string]string{}
	prefs := d.app.Preferences()
	lastTab := prefs.String("lastTab")
	var focus *deskSession
	// A topic opened while startup was waiting on kmem keeps its live tab,
	// regardless of where an older ID for it sits in the saved order.
	for _, id := range d.tabs {
		if s := d.sessions[id]; s != nil && s.running() && !d.hiddenID(id, "") {
			if slug := d.tabTopicCandidate(id); d.knownTabTopic(slug) {
				seen[slug] = id
			}
		}
	}
	for _, id := range d.tabs {
		s := d.sessions[id]
		if !slices.Contains(d.startupTabs, id) {
			keep = append(keep, id)
			continue
		}
		if d.hiddenID(id, "") || d.org.Ended[id] && (s == nil || !s.running()) {
			continue
		}
		slug := d.tabTopicCandidate(id)
		if slug == "" || !d.knownTabTopic(slug) || seen[slug] == id {
			keep = append(keep, id)
			continue
		}
		if (d.infos[id].Entrypoint == transcript.DirectLocalEntrypoint || d.legacyTranscriptRoute(id, d.infos[id]) != "" || s != nil && legacyLocalModel(s.model)) && seen[slug] == "" {
			seen[slug] = id
			keep = append(keep, id)
			continue
		}
		if prior := seen[slug]; prior != "" {
			if lastTab == id {
				lastTab = prior
			}
			if s != nil && d.current == s {
				focus = d.sessions[prior]
			}
			continue
		}
		topic, ok := cachedTopic(slug)
		if !ok {
			topic = topicInfo{Slug: slug, Title: firstNonEmpty(d.org.Titles[id], topicTitle(slug)), Scope: []string{slug}}
			rememberNewTopic(topic)
		}
		settings, configured := d.org.TopicSessions[slug]
		if !configured {
			settings = topicSessionSettings{Cwd: d.org.CodexTopics[slug], Codex: d.org.CodexTopics[slug] != "", Model: "default", Mode: "default"}
		}
		settings.Model = firstNonEmpty(settings.Model, "default")
		settings.Mode = firstNonEmpty(settings.Mode, "default")
		settings.Cwd = firstNonEmpty(settings.Cwd, firstNonEmpty(d.infos[id].Cwd, homeDir()))
		fresh := d.addSessionWithBackend(settings.Cwd, settings.Model, settings.Mode, false, settings.Codex)
		fresh.pickPending = true
		d.org.Kmem[fresh.id], d.org.Titles[fresh.id] = slug, topic.Title
		d.rememberTabTopic(slug)
		seen[slug] = fresh.id
		keep = append(keep, fresh.id)
		launches = append(launches, launch{fresh, topic, d.terms[id], settings, configured})
		if lastTab == id {
			lastTab = fresh.id
		}
		if s != nil && d.current == s {
			focus = fresh
		}
	}
	changed := len(launches) > 0 || len(keep) != len(d.tabs)
	if !changed {
		return
	}
	d.tabs = keep
	if len(launches) > 0 {
		d.saveOrgQuiet()
	}
	d.saveTabs()
	prefs.SetString("lastTab", lastTab)
	if focus != nil {
		d.open(focus.id)
	}
	for _, item := range launches {
		s, topic := item.s, item.topic
		switch {
		case ready.blocked != "":
			d.notify(s, "Could not start the topic session: "+ready.blocked+".")
		case item.term.PID != 0:
			d.notify(s, "The previous topic session is still open in a terminal. Close it there before starting a fresh session.")
		case d.runningKmemOwner(topic.Slug, s) != nil:
			d.notify(s, "The topic is already running in another session.")
		case item.configured:
			d.startTopicSession(s, topic, false, item.settings, nil)
		default:
			d.pickTopic(s, topic, false)
		}
	}
}
