package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDirectLocalExtensionsStayWithAttendedTab(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	h.ui(func() {
		h.d.cfg.DirectLocalRoot = root
		route := directLocalRoute("ollama:fixture")
		session := h.d.createSession(h.proj, route, "default")
		other := h.d.createSession(h.proj, route, "default")
		prefs := h.d.app.Preferences()
		prefs.SetString(prefDirectLocalExtension+session.id,
			`{"skill_name":"summarize","instructions":"End with one sentence","denied_tools":["Write","Edit"]}`)
		launch := func(s *deskSession) directLocalLaunch {
			opts, err := h.d.directLocalProcessOptions(s)
			if err != nil {
				t.Fatal(err)
			}
			var result directLocalLaunch
			if err := json.Unmarshal(opts.StartupInput, &result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		own := launch(session)
		if !strings.Contains(own.Engine.Prompt, "Owner-configured skill: summarize\nEnd with one sentence") ||
			!slices.Equal(own.Engine.DeniedTools, []string{"Write", "Edit"}) {
			t.Fatal("owner extension settings were not forwarded to the runtime")
		}
		unrelated := launch(other)
		if len(unrelated.Engine.DeniedTools) != 0 || strings.Contains(unrelated.Engine.Prompt, "Owner-configured skill") {
			t.Fatal("extension settings leaked into another Direct local tab")
		}
		if !h.d.canConfigureDirectExtension(session) {
			t.Fatal("owner controls were disabled for an attended Direct local tab")
		}
		other.hidden = true
		if h.d.canConfigureDirectExtension(other) {
			t.Fatal("operator tab could start a helper or change the extension policy")
		}
		prefs.SetString(prefDirectLocalExtension+session.id, `{"denied_tools":["*"]}`)
		if _, err := h.d.directLocalProcessOptions(session); err == nil {
			t.Fatal("invalid extension settings allowed a runtime to start without its policy")
		}
	})
}
