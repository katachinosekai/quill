package main

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/session"
)

const otherTopicModel = "Other model…"

type topicModelChoice struct {
	label      string
	modelID    string // the ordinary route, if one exists
	localModel string // the model name the server expects
}

func (d *desk) topicLocalModels(current string) []topicModelChoice {
	var choices []topicModelChoice
	seenIDs := make(map[string]bool)
	seenModels := make(map[string]bool)
	presets := d.localModelPresets()
	for _, preset := range presets {
		seenIDs[preset.modelID()] = true
	}
	add := func(id string) {
		if seenIDs[id] || session.LocalBaseURL(id) == "" {
			return
		}
		model := session.LocalModel(id)
		seenIDs[id], seenModels[model] = true, true
		choices = append(choices, topicModelChoice{label: id, modelID: id, localModel: model})
	}
	for _, id := range d.localModelList() {
		add(id)
	}
	for _, server := range d.localServers() {
		for _, model := range server.Models {
			if model = strings.TrimSpace(model); model != "" {
				add(serverModelID(server.Name, model))
			}
		}
	}
	if isLocal(current) {
		add(current)
	}
	for _, preset := range presets {
		if seenModels[preset.Model] {
			continue
		}
		seenModels[preset.Model] = true
		choices = append(choices, topicModelChoice{label: preset.Model + " (saved preset)", localModel: preset.Model})
	}
	return append(choices, topicModelChoice{label: otherTopicModel})
}

// showNewTopicSetup only collects the choices. The caller owns the pending tab
// and starts the topic after the user accepts the second dialog.
func (d *desk) showNewTopicSetup(s *deskSession, title string, start func(useCodex bool, model, mode string, preset *localModelPreset)) {
	backend := widget.NewSelect([]string{backendChatGPT, claudeAgent, backendLocal, backendDirectLocal}, nil)
	initial := claudeAgent
	if s.codex {
		initial = backendChatGPT
	} else if isLocal(s.model) {
		initial = backendOf(s.model)
	}
	codexDraft := &deskSession{codex: true, cwd: s.cwd, codexDefaultModel: s.codexDefaultModel, model: "default"}
	if s.codex {
		codexDraft.model = s.model
	}
	model, mode := widget.NewSelect(nil, nil), widget.NewSelect(nil, nil)
	manual := widget.NewEntry()
	manual.SetPlaceHolder("Model ID as known to the server")
	manualForm := widget.NewForm(widget.NewFormItem("Model ID", manual))
	manualForm.Hide()
	form := container.NewVBox(widget.NewForm(widget.NewFormItem("Backend", backend),
		widget.NewFormItem("Model", model), widget.NewFormItem("Permission mode", mode)), manualForm)
	picker := dialog.NewCustomWithoutButtons("New topic · "+title, form, d.win)
	var choices map[string]topicModelChoice
	next := widget.NewButton("Next", func() {
		choice := choices[model.Selected]
		if model.Selected == otherTopicModel {
			choice.localModel = strings.TrimSpace(manual.Text)
		}
		picker.Hide()
		useCodex := backend.Selected == backendChatGPT
		useDirect := backend.Selected == backendDirectLocal
		d.showTopicPresetPicker(title, choice, mode.Selected, picker.Show, func(model, mode string, preset *localModelPreset) {
			if useDirect {
				model = directLocalRoute(model)
			}
			start(useCodex, model, mode, preset)
		})
	})
	next.Importance = widget.HighImportance
	picker.SetButtons([]fyne.CanvasObject{widget.NewButton("Cancel", picker.Hide), next})
	refreshNext := func() {
		if model.Selected == otherTopicModel && strings.TrimSpace(manual.Text) == "" {
			next.Disable()
		} else {
			next.Enable()
		}
	}
	manual.OnChanged = func(string) { refreshNext() }
	model.OnChanged = func(selected string) {
		if selected == otherTopicModel {
			manualForm.Show()
		} else {
			manualForm.Hide()
		}
		form.Refresh()
		opts := modeChoices
		if backend.Selected == backendChatGPT {
			draft := &deskSession{codex: true, cwd: s.cwd, model: choices[selected].modelID, codexDefaultModel: s.codexDefaultModel}
			opts = d.composerModeOptions(draft)
		} else if backend.Selected == backendDirectLocal {
			opts = directLocalModes
		} else if backend.Selected == backendLocal {
			opts = localModes
		}
		setOptions(mode, opts)
		current := firstNonEmpty(mode.Selected, s.mode)
		if !contains(opts, current) {
			current = "default"
		}
		mode.SetSelected(current)
		refreshNext()
	}
	refreshModels := func(preferred string) {
		var available []topicModelChoice
		switch backend.Selected {
		case backendChatGPT:
			for _, id := range d.modelOptions(codexDraft) {
				available = append(available, topicModelChoice{label: id, modelID: id})
			}
		case backendLocal, backendDirectLocal:
			preferred = session.LocalRoute(preferred)
			available = d.topicLocalModels(session.LocalRoute(s.model))
			if preset, ok := d.localPreset(preferred); ok {
				for _, choice := range available {
					if choice.localModel == preset.Model {
						preferred = choice.label
						break
					}
				}
			}
		default:
			for _, id := range claudeModels {
				available = append(available, topicModelChoice{label: id, modelID: id})
			}
		}
		labels := make([]string, 0, len(available))
		choices = make(map[string]topicModelChoice, len(available))
		for _, choice := range available {
			labels = append(labels, choice.label)
			choices[choice.label] = choice
		}
		setOptions(model, labels)
		if _, ok := choices[preferred]; !ok {
			preferred = labels[0]
		}
		model.SetSelected(preferred)
	}
	var waiting *composerCatalog
	backend.OnChanged = func(value string) {
		preferred := s.model
		switch value {
		case backendChatGPT:
			preferred = codexDraft.model
			d.loadComposerCatalog(codexDraft, false)
			if catalog := d.codexCatalogs[s.cwd]; catalog != nil && catalog.loading && waiting != catalog {
				waiting = catalog
				catalog.onLoaded = append(catalog.onLoaded, func() {
					if backend.Selected == backendChatGPT {
						refreshModels(model.Selected)
					}
				})
			}
		case claudeAgent:
			if initial != claudeAgent {
				preferred = s.lastClaude
			}
		}
		refreshModels(preferred)
	}
	backend.SetSelected(initial)
	picker.Resize(fyne.NewSize(500, 270))
	picker.Show()
}

func (d *desk) showTopicPresetPicker(title string, choice topicModelChoice, mode string, back func(), start func(model, mode string, preset *localModelPreset)) {
	body := container.NewVBox(widget.NewLabel(firstNonEmpty(choice.localModel, choice.modelID) + " · " + mode))
	var picker *dialog.CustomDialog
	selectPreset := func(p localModelPreset) {
		picker.Hide()
		start(p.modelID(), mode, &p)
	}
	if choice.modelID != "" {
		defaults := widget.NewButton("Use defaults", func() {
			picker.Hide()
			start(choice.modelID, mode, nil)
		})
		defaults.Importance = widget.HighImportance
		body.Add(defaults)
	}
	if choice.localModel != "" {
		for _, p := range d.localModelPresets() {
			if p.Model == choice.localModel {
				body.Add(widget.NewButton(p.Name, func() { selectPreset(p) }))
			}
		}
		body.Add(widget.NewButton("Create preset", func() {
			p := localModelPreset{Model: choice.localModel, URL: session.LocalBaseURL(choice.modelID), Window: d.localWindows[choice.modelID]}
			d.localPresetDialog(p, false, selectPreset)
		}))
	}
	picker = dialog.NewCustomWithoutButtons("Model setup · "+title, container.NewVScroll(body), d.win)
	picker.SetButtons([]fyne.CanvasObject{
		widget.NewButton("Cancel", picker.Hide),
		widget.NewButton("Back", func() {
			picker.Hide()
			back()
		}),
	})
	picker.Resize(fyne.NewSize(500, 290))
	picker.Show()
}
