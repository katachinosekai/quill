package main

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/localagent"
	"github.com/katachinosekai/quill/internal/localserver"
	"github.com/katachinosekai/quill/internal/session"
)

const prefDirectLocalExtension = "directLocalExtension."

var directToolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type directLocalExtension struct {
	SkillName    string   `json:"skill_name,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
	DeniedTools  []string `json:"denied_tools,omitempty"`
}

func (cfg directLocalExtension) validate() error {
	if (cfg.SkillName == "") != (cfg.Instructions == "") || len(cfg.SkillName) > 80 ||
		strings.ContainsAny(cfg.SkillName, "\r\n") || len(cfg.Instructions) > 8192 {
		return errors.New("enter both a one-line skill name and instructions or clear both (80 bytes for the name, 8 KiB for the instructions)")
	}
	if len(cfg.DeniedTools) > 64 {
		return errors.New("block up to 64 tools")
	}
	for _, name := range cfg.DeniedTools {
		if !directToolName.MatchString(name) {
			return errors.New("use exact tool names with up to 64 letters, digits, underscores or hyphens")
		}
	}
	return nil
}

func (d *desk) directLocalExtension(id string) (directLocalExtension, error) {
	var cfg directLocalExtension
	raw := d.app.Preferences().String(prefDirectLocalExtension + id)
	if raw != "" && (json.Unmarshal([]byte(raw), &cfg) != nil || cfg.validate() != nil) {
		return directLocalExtension{}, errors.New("Direct local extensions are invalid. Review and save them in the session inspector")
	}
	return cfg, nil
}

func (cfg directLocalExtension) apply(opts *localagent.Options) {
	opts.DeniedTools = cfg.DeniedTools
	if cfg.SkillName != "" {
		opts.Prompt += "\n\nOwner-configured skill: " + cfg.SkillName + "\n" + cfg.Instructions
	}
}

func (d *desk) canConfigureDirectExtension(s *deskSession) bool {
	return d.canConfigureDirectMCP(s) && !isHiddenSession(s)
}

func (d *desk) showDirectExtension(s *deskSession) {
	if !d.canConfigureDirectExtension(s) {
		return
	}
	route, cwd := s.model, s.cwd
	cfg, loadErr := d.directLocalExtension(s.id)
	name, instructions, blocked := widget.NewEntry(), widget.NewMultiLineEntry(), widget.NewMultiLineEntry()
	instructions.SetMinRowsVisible(5)
	blocked.SetMinRowsVisible(3)
	name.SetText(cfg.SkillName)
	instructions.SetText(cfg.Instructions)
	blocked.SetText(strings.Join(cfg.DeniedTools, "\n"))
	note := "Quill sends the saved skill instructions to this tab’s model. List exact tool names, one per line, to block their use in this tab. Restart a running session to apply changes."
	if loadErr != nil {
		note = loadErr.Error() + ". Saving replaces the invalid values."
	}
	form := dialog.NewForm("Direct local extensions", "Save extensions", "Cancel", []*widget.FormItem{
		widget.NewFormItem("", inspectorText(note)),
		widget.NewFormItem("Skill name", name),
		widget.NewFormItem("Skill instructions", instructions),
		widget.NewFormItem("Blocked tools", blocked),
	}, func(ok bool) {
		if !ok || !d.canConfigureDirectExtension(s) || route != s.model || cwd != s.cwd {
			return
		}
		cfg := directLocalExtension{
			SkillName: strings.TrimSpace(name.Text), Instructions: strings.TrimSpace(instructions.Text),
			DeniedTools: strings.Fields(blocked.Text),
		}
		if err := cfg.validate(); err != nil {
			dialog.ShowError(err, d.win)
			return
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			dialog.ShowError(err, d.win)
			return
		}
		if len(cfg.DeniedTools) == 0 && cfg.SkillName == "" {
			d.app.Preferences().RemoveValue(prefDirectLocalExtension + s.id)
		} else {
			d.app.Preferences().SetString(prefDirectLocalExtension+s.id, string(raw))
		}
	}, d.win)
	form.Resize(fyne.NewSize(620, 400))
	form.Show()
}

func (d *desk) showDirectLocalHelper(s *deskSession) {
	if !d.canConfigureDirectExtension(s) {
		return
	}
	route, cwd := s.model, s.cwd
	config := directLocalProviderConfig(route)
	if err := localserver.Validate(config); err != nil {
		dialog.ShowError(err, d.win)
		return
	}
	matches := func() bool {
		current := directLocalProviderConfig(route)
		return d.canConfigureDirectExtension(s) && s.model == route && s.cwd == cwd &&
			current.URL == config.URL && current.Model == config.Model && current.APIKey == config.APIKey
	}
	name, task := widget.NewEntry(), widget.NewMultiLineEntry()
	task.SetMinRowsVisible(6)
	form := dialog.NewForm("Run a Direct local helper", "Send task", "Cancel", []*widget.FormItem{
		widget.NewFormItem("", inspectorText("Quill sends the name and task to "+config.Model+" via "+config.URL+". The helper has no tools or chat history. Its reply opens here.")),
		widget.NewFormItem("Helper name", name),
		widget.NewFormItem("Task and context", task),
	}, func(ok bool) {
		if !ok {
			return
		}
		if !matches() {
			dialog.ShowError(errors.New("the Direct local tab changed. Open the helper again to check the selected model"), d.win)
			return
		}
		log, history, err := d.directLocalFiles(s.id)
		if err == nil {
			err = verifyDirectLocalHistory(log, history, directLocalHeader(route, config.URL, cwd))
		}
		if err != nil {
			dialog.ShowError(err, d.win)
			return
		}
		d.runDirectLocalHelper(config, name.Text, task.Text, matches)
	}, d.win)
	form.Resize(fyne.NewSize(620, 340))
	form.Show()
}

func directLocalProviderConfig(route string) localserver.Config {
	return localserver.Config{URL: session.LocalBaseURL(route), Model: session.LocalModel(route), APIKey: session.LocalAPIKey(route)}
}

func (d *desk) runDirectLocalHelper(cfg localserver.Config, name, task string, matches func() bool) {
	ctx, cancel := context.WithCancel(context.Background())
	running := dialog.NewCustom("Direct local helper", "Cancel", widget.NewLabel("Waiting for the model…"), d.win)
	closed := false
	running.SetOnClosed(func() {
		closed = true
		cancel()
	})
	running.Show()
	go func() {
		defer cancel()
		answer, err := localagent.RunHelper(ctx, cfg, name, task)
		d.do(func() {
			if closed {
				return
			}
			running.Hide()
			if !matches() {
				return
			}
			if err != nil {
				dialog.ShowError(err, d.win)
				return
			}
			result := container.NewVScroll(inspectorText(answer))
			popup := dialog.NewCustom(strings.TrimSpace(name), "Close", result, d.win)
			popup.SetButtons([]fyne.CanvasObject{
				widget.NewButton("Copy reply", func() { d.win.Clipboard().SetContent(answer) }),
				widget.NewButton("Close", func() { popup.Hide() }),
			})
			popup.Resize(fyne.NewSize(620, 440))
			popup.Show()
		})
	}()
}
