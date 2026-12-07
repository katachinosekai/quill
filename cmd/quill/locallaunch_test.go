package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/katachinosekai/quill/internal/session"
)

func TestSavedPresetLaunchAndResume(t *testing.T) {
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
	h.ui(func() {
		h.d.createSession(h.proj, "default", "default")
		if err := h.d.saveLocalModelPreset("", preset); err != nil {
			t.Fatal(err)
		}
		h.d.launchLocalPreset(preset)
	})
	h.eventually("the preset session is started", func() bool {
		s := h.d.current
		return s != nil && s.model == preset.modelID() && s.cwd == h.proj && s.running()
	})
	var id string
	h.ui(func() {
		s := h.d.current
		id = s.id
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
		return !h.d.sessions[id].running()
	})
	resp, err := http.Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatalf("closing the session stopped an external server: %v", err)
	}
	resp.Body.Close()
}
