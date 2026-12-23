package main

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/codex"
	"github.com/katachinosekai/quill/internal/session"
)

func topicOverlaySelect(t *testing.T, h *harness, option string) *widget.Select {
	t.Helper()
	var found *widget.Select
	for _, overlay := range h.w.Canvas().Overlays().List() {
		deepWalk(overlay, func(obj fyne.CanvasObject) {
			if selectBox, ok := obj.(*widget.Select); ok && contains(selectBox.Options, option) {
				found = selectBox
			}
		})
	}
	if found == nil {
		t.Fatalf("no selector offers %q", option)
	}
	return found
}

func topicOverlayEntry(t *testing.T, h *harness, match func(*widget.Entry) bool) *widget.Entry {
	t.Helper()
	var found *widget.Entry
	for _, overlay := range h.w.Canvas().Overlays().List() {
		deepWalk(overlay, func(obj fyne.CanvasObject) {
			if entry, ok := obj.(*widget.Entry); ok && match(entry) {
				found = entry
			}
		})
	}
	if found == nil {
		t.Fatal("no matching entry in setup dialog")
	}
	return found
}

func tapTopicSetup(t *testing.T, h *harness, text string) {
	t.Helper()
	button := overlayButton(h, text)
	if button == nil {
		t.Fatalf("no %q action in setup dialog", text)
	}
	test.Tap(button)
}

func TestNewTopicSetupLocalPresetChoices(t *testing.T) {
	h := newHarness(t)
	defer session.SetLocalServers(nil)
	h.ui(func() {
		ordinary := session.LocalPrefix + "matching-model"
		h.d.localModels = []string{ordinary}
		matching := localModelPreset{Name: "matching-preset", Model: "matching-model", URL: "http://127.0.0.1:9991"}
		other := localModelPreset{Name: "other-preset", Model: "other-model", URL: "http://127.0.0.1:9992"}
		for _, preset := range []localModelPreset{matching, other} {
			if _, err := h.d.saveLocalModelPreset("", preset); err != nil {
				t.Fatal(err)
			}
		}
		var started string
		h.d.showNewTopicSetup(&deskSession{model: "sonnet", mode: "auto"}, "Example topic", func(useCodex bool, model, mode string, preset *localModelPreset) {
			started = model
			if useCodex || mode != "plan" || preset == nil || preset.Name != other.Name {
				t.Fatalf("unexpected selection: %q, %q, %v", model, mode, preset)
			}
		})
		topicOverlaySelect(t, h, backendDirectLocal).SetSelected(backendDirectLocal)
		models := topicOverlaySelect(t, h, ordinary)
		if contains(models.Options, matching.modelID()) || contains(models.Options, matching.Model+" (saved preset)") {
			t.Fatal("ordinary model was duplicated by its preset")
		}
		modes := topicOverlaySelect(t, h, "plan")
		if contains(modes.Options, "auto") || modes.Selected != "default" {
			t.Fatal("local setup kept an unsupported permission mode")
		}
		modes.SetSelected("plan")
		tapTopicSetup(t, h, "Next")
		if overlayButton(h, "Use defaults") == nil || overlayButton(h, matching.Name) == nil || overlayButton(h, other.Name) != nil {
			t.Fatal("ordinary model setup did not offer defaults and its matching preset only")
		}
		tapTopicSetup(t, h, "Back")
		if models.Selected != ordinary || modes.Selected != "plan" || started != "" {
			t.Fatal("Back did not preserve the selected model and mode")
		}
		models.SetSelected(other.Model + " (saved preset)")
		tapTopicSetup(t, h, "Next")
		if overlayButton(h, "Use defaults") != nil {
			t.Fatal("a preset-only model offered to start with defaults")
		}
		tapTopicSetup(t, h, other.Name)
		if started != directLocalRoute(other.modelID()) || len(h.w.Canvas().Overlays().List()) != 0 {
			t.Fatal("selecting a saved preset did not close setup and start the topic")
		}
	})
}

func TestNewTopicSetupCreatesPresetForUnlistedModel(t *testing.T) {
	h := newHarness(t)
	defer session.SetLocalServers(nil)
	h.ui(func() {
		const modelName = "test/standalone"
		var started *localModelPreset
		h.d.showNewTopicSetup(&deskSession{model: "default", mode: "default"}, "Example topic", func(useCodex bool, model, mode string, preset *localModelPreset) {
			started = preset
			if useCodex || preset == nil || model != directLocalRoute(preset.modelID()) || mode != "default" {
				t.Fatalf("unexpected selection: %q, %q, %v", model, mode, preset)
			}
		})
		topicOverlaySelect(t, h, backendDirectLocal).SetSelected(backendDirectLocal)
		topicOverlaySelect(t, h, otherTopicModel).SetSelected(otherTopicModel)
		if next := overlayButton(h, "Next"); next == nil || !next.Disabled() {
			t.Fatal("unlisted model ID must be filled before proceeding")
		}
		topicOverlayEntry(t, h, func(e *widget.Entry) bool { return e.PlaceHolder == "Model ID as known to the server" }).SetText(modelName)
		tapTopicSetup(t, h, "Next")
		tapTopicSetup(t, h, "Create preset")
		if e := topicOverlayEntry(t, h, func(e *widget.Entry) bool { return e.Text == modelName }); !e.Disabled() {
			t.Fatal("the preset editor did not fix the selected model ID")
		}
		tapTopicSetup(t, h, "Cancel")
		if started != nil || len(h.d.localModelPresets()) != 0 || overlayButton(h, "Create preset") == nil {
			t.Fatal("canceling the editor must return to the preset picker")
		}
		tapTopicSetup(t, h, "Create preset")
		topicOverlayEntry(t, h, func(e *widget.Entry) bool { return e.PlaceHolder == "my-model" }).SetText("first-preset")
		topicOverlayEntry(t, h, func(e *widget.Entry) bool { return e.PlaceHolder == "http://127.0.0.1:8080" }).SetText("http://127.0.0.1:9988/v1")
		tapTopicSetup(t, h, "Save and start topic")
		if started == nil || started.Model != modelName || started.URL != "http://127.0.0.1:9988" || len(h.d.localModelPresets()) != 1 {
			t.Fatal("setup did not save and select the normalized preset")
		}
	})
}

func TestNewTopicSetupUsesCodexCatalog(t *testing.T) {
	h := newHarness(t)
	h.ui(func() {
		h.d.codexCatalogs = map[string]*composerCatalog{h.proj: {Catalog: codex.Catalog{
			Models: []codex.ModelInfo{{Model: "codex-test"}, {Model: "hidden-test", Hidden: true}},
			Modes:  []codex.ModeInfo{{Mode: "plan", Model: "codex-test"}},
		}}}
		var started string
		h.d.showNewTopicSetup(&deskSession{codex: true, cwd: h.proj, model: "default", mode: "default"}, "Example topic", func(useCodex bool, model, mode string, preset *localModelPreset) {
			started = model
			if !useCodex || mode != "plan" || preset != nil {
				t.Fatalf("unexpected selection: %q, %q, %v", model, mode, preset)
			}
		})
		models := topicOverlaySelect(t, h, "codex-test")
		if contains(models.Options, "hidden-test") || contains(models.Options, "sonnet") {
			t.Fatal("model picker offered an unrelated model")
		}
		models.SetSelected("codex-test")
		topicOverlaySelect(t, h, "plan").SetSelected("plan")
		tapTopicSetup(t, h, "Next")
		if overlayButton(h, "Create preset") != nil {
			t.Fatal("Codex model setup offered a local preset")
		}
		tapTopicSetup(t, h, "Use defaults")
		if started != "codex-test" {
			t.Fatalf("started %q", started)
		}
	})
}
