package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katachinosekai/quill/internal/session"
)

func TestSavedPresetTopicLaunchAndResume(t *testing.T) {
	h := newDeskHarness(t, false)
	defer h.d.localLauncher.Close()
	defer session.SetLocalServers(nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen-test"}]}`))
	}))
	defer server.Close()

	preset := localModelPreset{Name: "qwen", URL: server.URL, Model: "qwen-test", Key: "test-key", Window: 81920}
	topic := topicInfo{Slug: "preset-topic", Title: "Preset topic"}
	want := topicSessionSettings{Model: preset.modelID(), Mode: "acceptEdits", Cwd: h.proj, Preset: true}
	h.ui(func() {
		s := h.d.createSession(h.proj, "default", "default")
		s.pickPending = true
		h.d.storeLocalModelPresets([]localModelPreset{preset})
		h.d.startTopicSession(s, topic, true, want, &preset)
	})
	h.eventually("the preset session is started", func() bool {
		s := h.d.current
		return s != nil && s.running() && strings.Contains(sentText(s), "coordinator; kmem name")
	})
	var id string
	h.ui(func() {
		s := h.d.current
		id = s.id
		if s.pickPending || h.d.org.TopicSessions[topic.Slug] != want || h.d.org.Kmem[id] != topic.Slug ||
			s.model != want.Model || s.mode != want.Mode || s.cwd != want.Cwd {
			t.Fatal("the topic and its launch settings were not committed")
		}
		if strings.Contains(h.d.app.Preferences().String("sidebarOrg"), preset.Key) {
			t.Fatal("topic metadata includes the local server key")
		}
		if !s.presetReady() || !slices.Contains(h.d.localEnv(s.model), "CLAUDE_CODE_MAX_CONTEXT_TOKENS=81920") {
			t.Fatal("expected a ready preset lease and its configured context")
		}
		h.d.endSession(id)
	})
	h.eventually("the preset session has stopped", func() bool {
		s := h.d.sessions[id]
		return !s.running() && !s.presetReady()
	})
	h.ui(func() { h.d.resumeSession(id) })
	h.eventually("resumed session reacquires its preset", func() bool {
		s := h.d.sessions[id]
		return s.running() && s.presetReady()
	})
	h.ui(func() { h.d.endSession(id) })
	h.eventually("the resumed session has stopped", func() bool {
		return !h.d.sessions[id].running() && !h.d.sessions[id].presetReady()
	})
	var reopened *deskSession
	h.ui(func() {
		h.d.closeTab(id)
		h.d.loadOrg()
		reopened = h.d.openTopic(topic.Slug)
		if reopened == nil || reopened.id == id {
			t.Fatal("reopening should create a fresh topic coordinator")
		}
	})
	h.eventually("fresh coordinator uses the saved settings", func() bool {
		return reopened.running() && reopened.presetReady() && reopened.cwd == want.Cwd &&
			reopened.model == want.Model && reopened.mode == want.Mode && h.d.org.Kmem[reopened.id] == topic.Slug
	})
	h.ui(func() { h.d.endSession(reopened.id) })
	h.eventually("the reopened session has stopped", func() bool {
		return !reopened.running() && !reopened.presetReady()
	})
	resp, err := http.Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatalf("closing the session stopped an external server: %v", err)
	}
	resp.Body.Close()
}

func TestLocalTopicLaunchFailureKeepsPicker(t *testing.T) {
	h := newDeskHarness(t, false)
	defer h.d.localLauncher.Close()
	defer session.SetLocalServers(nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") == "refused" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"test-model"}]}`))
	}))
	defer server.Close()
	var s *deskSession
	topic := topicInfo{Slug: "failed-topic", Title: "Failed topic"}
	preset := localModelPreset{Name: "local", URL: server.URL, Model: "test-model", Key: "refused"}
	settings := topicSessionSettings{Model: preset.modelID(), Mode: "acceptEdits", Cwd: h.proj, Preset: true}
	launch := func() {
		h.d.storeLocalModelPresets([]localModelPreset{preset})
		h.d.startTopicSession(s, topic, true, settings, &preset)
	}
	checkUnpicked := func() {
		if _, exists := cachedTopic(topic.Slug); exists || !s.pickPending || s.presetReady() || s.running() ||
			h.d.org.Kmem[s.id] != "" || h.d.org.TopicSessions[topic.Slug] != (topicSessionSettings{}) ||
			s.model != "default" || s.mode != "default" || s.cwd != h.proj {
			t.Fatal("failed launch changed the pending tab or committed the topic")
		}
		if e, _ := cardWidgets(h); e == nil {
			t.Fatal("the picker is gone after the launch failed")
		}
	}
	h.ui(func() {
		s = h.d.createSession(h.proj, "default", "default")
		h.d.showTopicPicker(s)
		launch()
	})
	h.eventually("server failure", func() bool {
		return s.cancelTopicLaunch == nil && strings.Contains(sentText(s), "Could not start local")
	})
	h.ui(func() {
		checkUnpicked()
		preset.Key = "valid"
		settings.Cwd = filepath.Join(h.proj, "missing")
		launch()
	})
	h.eventually("process failure", func() bool {
		return s.cancelTopicLaunch == nil && strings.Contains(sentText(s), "Could not start the topic session")
	})
	h.ui(func() {
		checkUnpicked()
		preset.Key = "changed"
		settings.Cwd = h.proj
		launch()
	})
	h.eventually("retry with the same server and a different key", func() bool {
		return !s.pickPending && s.running() && s.presetReady()
	})
}

func TestLocalTopicLaunchCanceledBeforeReady(t *testing.T) {
	for _, action := range []string{"cancel progress", "close tab"} {
		t.Run(action, func(t *testing.T) {
			h := newDeskHarness(t, false)
			defer h.d.localLauncher.Close()
			defer session.SetLocalServers(nil)
			probe, canceled := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(probe)
				<-r.Context().Done()
				close(canceled)
			}))
			defer server.Close()
			var s *deskSession
			topic := topicInfo{Slug: "canceled-topic", Title: "Canceled topic"}
			preset := localModelPreset{Name: "local", URL: server.URL, Model: "test-model"}
			h.ui(func() {
				s = h.d.createSession(h.proj, "default", "default")
				h.d.showTopicPicker(s)
				h.d.storeLocalModelPresets([]localModelPreset{preset})
				settings := topicSessionSettings{Model: preset.modelID(), Mode: "acceptEdits", Cwd: h.proj, Preset: true}
				h.d.startTopicSession(s, topic, true, settings, &preset)
			})
			select {
			case <-probe:
			case <-time.After(2 * time.Second):
				t.Fatal("the local server was not probed")
			}
			h.ui(func() {
				if !s.pickPending || h.d.org.Kmem[s.id] != "" || s.running() {
					t.Fatal("topic was opened before its server was ready")
				}
				if action == "close tab" {
					h.d.closeTab(s.id)
				} else {
					tapDialogButton(t, h, "Cancel")
				}
			})
			select {
			case <-canceled:
			case <-time.After(2 * time.Second):
				t.Fatal("the local server probe was not canceled")
			}
			h.eventually("launch canceled", func() bool { return s.cancelTopicLaunch == nil })
			h.ui(func() {
				if _, exists := cachedTopic(topic.Slug); exists || !s.pickPending || s.presetReady() ||
					s.running() || h.d.org.Kmem[s.id] != "" || strings.Contains(sentText(s), "Could not start") {
					t.Fatal("canceling committed the topic, kept a lease, or showed an error")
				}
			})
		})
	}
}

func TestLocalTopicMissingPresetCanBeReplaced(t *testing.T) {
	h := newDeskHarness(t, false)
	defer h.d.localLauncher.Close()
	defer session.SetLocalServers(nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"new-model"}]}`))
	}))
	defer server.Close()
	old := localModelPreset{Name: "renamed-model", Model: "old-model"}
	replacement := localModelPreset{Name: old.Name, URL: server.URL, Model: "new-model"}
	topic := topicInfo{Slug: "configured-topic", Title: "Configured topic"}
	settings := topicSessionSettings{Model: old.modelID(), Mode: "acceptEdits", Cwd: h.proj, Preset: true}
	var s *deskSession
	h.ui(func() {
		h.d.org.TopicSessions = map[string]topicSessionSettings{topic.Slug: settings}
		h.d.storeLocalModelPresets([]localModelPreset{replacement})
		s = h.d.openTopicInfo(topic, false, homeDir())
		tapDialogButton(t, h, "Cancel")
		if !s.pickPending || h.d.org.TopicSessions[topic.Slug] != settings {
			t.Fatal("canceling recovery changed the saved settings")
		}
		h.d.pickTopic(s, topic, false)
		modelLabel := replacement.Model + " (saved preset)"
		topicOverlaySelect(t, h, modelLabel).SetSelected(modelLabel)
		tapDialogButton(t, h, "Next")
		tapDialogButton(t, h, replacement.Name)
	})
	settings.Model = replacement.modelID()
	h.eventually("replacement preset is ready and saved", func() bool {
		return !s.pickPending && s.running() && s.presetReady() && h.d.org.TopicSessions[topic.Slug] == settings
	})
}
