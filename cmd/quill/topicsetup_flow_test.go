package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/session"
)

func TestNewTopicCardStartsSelectedLocalPreset(t *testing.T) {
	h := newDeskHarness(t, false)
	topicKmem(t, h)
	defer h.d.localLauncher.Close()
	defer session.SetLocalServers(nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"topic-test-model"}]}`))
	}))
	defer server.Close()

	preset := localModelPreset{Name: "topic-test", URL: server.URL, Model: "topic-test-model", Key: "test-key"}
	var s *deskSession
	h.ui(func() {
		if _, err := h.d.saveLocalModelPreset("", preset); err != nil {
			t.Fatal(err)
		}
		h.d.createSession(h.proj, "default", "default")
		h.d.newSessionDialog()
		s = h.d.current
	})
	browseAll(h)
	h.eventually("topic card rendered", func() bool {
		return strings.Contains(strings.Join(cardButtons(h), "|"), "Beta")
	})

	selectOption := func(option string) {
		t.Helper()
		var target *widget.Select
		deepWalk(h.w.Canvas().Overlays().Top(), func(o fyne.CanvasObject) {
			if sel, ok := o.(*widget.Select); ok && contains(sel.Options, option) {
				target = sel
			}
		})
		if target == nil {
			t.Fatalf("topic dialog is missing %q", option)
		}
		target.SetSelected(option)
	}
	h.ui(func() {
		e, _ := cardWidgets(h)
		e.SetText("Local workshop")
		_, newTopic := cardWidgets(h)
		test.Tap(newTopic)
		selectOption(backendLocal)
		selectOption("topic-test-model (saved preset)")
		selectOption("plan")
		tapDialogButton(t, h, "Next")
		if !s.pickPending || h.d.org.Kmem[s.id] != "" {
			t.Fatal("the topic was committed before its preset was selected")
		}
		tapDialogButton(t, h, preset.Name)
	})
	h.eventually("selected preset starts the new topic coordinator", func() bool {
		return s.running() && s.presetReady() && strings.Contains(sentText(s), "This topic is new")
	})
	h.ui(func() {
		if s.pickPending || s.model != preset.modelID() || s.mode != "plan" || s.cwd != h.proj ||
			h.d.org.Kmem[s.id] != "local-workshop" || h.d.org.Titles[s.id] != "Local workshop" {
			t.Fatalf("topic setup lost the selected settings: pending=%v model=%q mode=%q cwd=%q topic=%q title=%q",
				s.pickPending, s.model, s.mode, s.cwd, h.d.org.Kmem[s.id], h.d.org.Titles[s.id])
		}
		h.d.endSession(s.id)
	})
	h.eventually("topic coordinator has stopped", func() bool { return !s.running() })
}
