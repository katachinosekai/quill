package main

import (
	"reflect"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/katachinosekai/quill/internal/session"
)

func TestLocalModelPresetValidation(t *testing.T) {
	managed := localModelPreset{
		Name: "model-1", URL: "http://127.0.0.1:8080/", Model: "owner/model",
		Executable: "/path with spaces/llama-server", Args: []string{"--model", "/path with spaces/model.gguf"},
	}
	for _, tt := range []struct {
		label  string
		change func(*localModelPreset)
	}{
		{"disallowed name", func(p *localModelPreset) { p.Name = "route/to" }},
		{"no model", func(p *localModelPreset) { p.Model = "" }},
		{"negative context", func(p *localModelPreset) { p.Window = -1 }},
		{"non-loopback", func(p *localModelPreset) { p.URL = "http://192.168.0.5:8080" }},
		{"DNS host", func(p *localModelPreset) { p.URL = "http://localhost:8080" }},
		{"missing port", func(p *localModelPreset) { p.URL = "http://127.0.0.1" }},
		{"zero port", func(p *localModelPreset) { p.URL = "http://127.0.0.1:0" }},
		{"large port", func(p *localModelPreset) { p.URL = "http://127.0.0.1:65536" }},
		{"encrypted managed URL", func(p *localModelPreset) { p.URL = "https://127.0.0.1:8080" }},
		{"managed URL path", func(p *localModelPreset) { p.URL = "http://127.0.0.1:8080/api" }},
		{"credentials in URL", func(p *localModelPreset) { p.URL = "http://u:k@127.0.0.1:8080" }},
		{"host override", func(p *localModelPreset) { p.Args = []string{"--host", "0.0.0.0"} }},
		{"port override", func(p *localModelPreset) { p.Args = []string{"--port=8081"} }},
		{"short port override", func(p *localModelPreset) { p.Args = []string{"-p", "8081"} }},
		{"attached short port override", func(p *localModelPreset) { p.Args = []string{"-p8081"} }},
		{"external with args", func(p *localModelPreset) { p.Executable = "" }},
	} {
		t.Run(tt.label, func(t *testing.T) {
			p := managed
			tt.change(&p)
			if _, err := p.normalized(); err == nil {
				t.Fatal("invalid preset accepted")
			}
		})
	}
	normal, err := managed.normalized()
	if err != nil || normal.URL != "http://127.0.0.1:8080" || !reflect.DeepEqual(normal.Args, managed.Args) {
		t.Fatalf("valid managed preset was changed or rejected: %+v (%v)", normal, err)
	}
	managed.URL = "http://[::1]:8080"
	if _, err := managed.normalized(); err != nil {
		t.Fatalf("IPv6 loopback rejected: %v", err)
	}
	remote := localModelPreset{Name: "external", URL: "https://example.com/anthropic", Model: "owner/model"}
	if _, err := remote.normalized(); err != nil {
		t.Fatalf("external preset rejected: %v", err)
	}
	remote.URL += "/v1/"
	if p, err := remote.normalized(); err != nil || p.URL != "https://example.com/anthropic" {
		t.Fatalf("API version suffix is removed before Claude appends it: %+v (%v)", p, err)
	}
}

func TestLocalModelPresetArgs(t *testing.T) {
	for _, s := range []string{`"--port 8080"`, `[7]`, `[null]`, `null`, `--foo bar`} {
		if _, err := parseLocalPresetArgs(s); err == nil {
			t.Fatalf("invalid argument array %q was accepted", s)
		}
	}
	got, err := parseLocalPresetArgs(`["--model","path with spaces", "", "$HOME"]`)
	if want := []string{"--model", "path with spaces", "", "$HOME"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("argument boundaries changed: %q (%v)", got, err)
	}
}

func TestLocalModelPresetRegistryAndSettings(t *testing.T) {
	h := newHarness(t)
	defer session.SetLocalServers(nil)
	h.ui(func() {
		h.d.saveLocalServers([]localServerConf{{Name: "preset-old", URL: "http://127.0.0.1:8081"}})
		p := localModelPreset{Name: "old", URL: "https://example.com/anthropic", Model: "owner/model", Key: "test-key", Window: 8192}
		if _, err := h.d.saveLocalModelPreset("", p); err == nil {
			t.Fatal("preset could overwrite legacy server")
		}
		p.Name = "remote"
		if _, err := h.d.saveLocalModelPreset("", p); err != nil {
			t.Fatal(err)
		}
		if _, err := h.d.saveLocalModelPreset("", p); err == nil {
			t.Fatal("adding a duplicate preset replaced the saved preset")
		}
		if err := h.d.saveLocalServer("", localServerConf{Name: p.serverName(), URL: p.URL}); err == nil {
			t.Fatal("ordinary local server could replace a preset")
		}
		if local := h.d.localModelList(); contains(local, p.modelID()) {
			t.Fatalf("saved preset became eligible for ordinary auto-selection: %v", local)
		}
		if got := session.LocalBaseURL(p.modelID()); got != p.URL {
			t.Fatalf("preset URL = %q, want %q", got, p.URL)
		}
		if got := session.LocalEnv(p.modelID()); !contains(got, "ANTHROPIC_AUTH_TOKEN=test-key") {
			t.Fatal("preset API key was missing from session environment")
		}
		if got := h.d.localEnv(p.modelID()); !contains(got, "CLAUDE_CODE_MAX_CONTEXT_TOKENS=8192") {
			t.Fatalf("preset context window missing: %v", got)
		}
		if got := session.LocalBaseURL("local:preset-old/legacy-model"); !strings.HasSuffix(got, ":8081") {
			t.Fatalf("existing local server went missing: %q", got)
		}
		p.Window = 0
		if _, err := h.d.saveLocalModelPreset(p.Name, p); err != nil {
			t.Fatal(err)
		}
		if got := h.d.localEnv(p.modelID()); len(got) > 0 {
			t.Fatalf("edited preset kept its old context window: %v", got)
		}
		h.d.saveLocalServers(nil)
		h.d.localModelsDialog()
		if overlayButton(h, "Launch Session") != nil || overlayButton(h, "Add preset…") != nil {
			t.Fatal("Settings still offers to launch or create a preset")
		}
		remove := overlayButton(h, "Remove")
		if overlayButton(h, "Edit") == nil || remove == nil {
			t.Fatal("Settings lost its preset management controls")
		}
		test.Tap(remove)
		if len(h.d.localModelPresets()) != 0 || session.LocalBaseURL(p.modelID()) != "" {
			t.Fatal("removed preset remained in preferences or the registry")
		}
	})
}
