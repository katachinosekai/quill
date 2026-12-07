package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/localserver"
)

const prefLocalModelPresets = "localModelPresets"

type localModelPreset struct {
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	Key        string   `json:"key,omitempty"`
	Model      string   `json:"model"`
	Executable string   `json:"executable,omitempty"`
	Window     int      `json:"window,omitempty"`
	Args       []string `json:"args,omitempty"`
}

func (p localModelPreset) serverName() string { return "preset-" + p.Name }

func (p localModelPreset) modelID() string { return serverModelID(p.serverName(), p.Model) }

var localPresetName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (p localModelPreset) normalized() (localModelPreset, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Model = strings.TrimSpace(p.Model)
	p.URL = strings.TrimRight(strings.TrimSpace(p.URL), "/")
	p.Executable = strings.TrimSpace(p.Executable)
	if !localPresetName.MatchString(p.Name) {
		return p, fmt.Errorf("use 1–64 lowercase letters, numbers, hyphens, or underscores for the name and start with a letter or number")
	}
	if p.Model == "" || strings.ContainsRune(p.Model, 0) {
		return p, fmt.Errorf("enter the model ID as it is known to the server")
	}
	if p.Window < 0 {
		return p, fmt.Errorf("enter a nonnegative context window")
	}
	if strings.ContainsRune(p.Executable, 0) {
		return p, fmt.Errorf("enter a valid server executable")
	}
	for _, arg := range p.Args {
		if strings.ContainsRune(arg, 0) {
			return p, fmt.Errorf("enter valid server arguments")
		}
	}
	if err := localserver.Validate(p.serverConfig()); err != nil {
		return p, err
	}
	// Claude Code expects the base URL and adds /v1/messages itself.
	u, _ := url.Parse(p.URL)
	if strings.HasSuffix(u.EscapedPath(), "/v1") {
		u.Path = strings.TrimSuffix(u.Path, "/v1")
		u.RawPath = strings.TrimSuffix(u.RawPath, "/v1")
		p.URL = u.String()
	}
	return p, nil
}

func (p localModelPreset) serverConfig() localserver.Config {
	return localserver.Config{
		URL: p.URL, Model: p.Model, APIKey: p.Key,
		Executable: p.Executable, Args: p.Args,
	}
}

func parseLocalPresetArgs(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var values []*string
	if err := json.Unmarshal([]byte(s), &values); err != nil || values == nil {
		return nil, fmt.Errorf("enter arguments as a JSON array of strings")
	}
	args := make([]string, 0, len(values))
	for _, value := range values {
		if value == nil {
			return nil, fmt.Errorf("enter arguments as a JSON array of strings")
		}
		args = append(args, *value)
	}
	return args, nil
}

func (d *desk) localModelPresets() []localModelPreset {
	var out []localModelPreset
	if err := json.Unmarshal([]byte(d.app.Preferences().String(prefLocalModelPresets)), &out); err != nil {
		return nil
	}
	return out
}

func (d *desk) storeLocalModelPresets(list []localModelPreset) {
	for _, old := range d.localModelPresets() {
		delete(d.localWindows, old.modelID())
	}
	body, _ := json.Marshal(list)
	d.app.Preferences().SetString(prefLocalModelPresets, string(body))
	d.applyLocalServers()
}

func (d *desk) saveLocalModelPreset(oldName string, preset localModelPreset) (localModelPreset, error) {
	p, err := preset.normalized()
	if err != nil {
		return localModelPreset{}, err
	}
	if oldName != "" && oldName != p.Name {
		return localModelPreset{}, fmt.Errorf("the saved model preset name is fixed")
	}
	for _, c := range d.localServers() {
		if c.Name == p.serverName() {
			return localModelPreset{}, fmt.Errorf("%q is already used by a local server", c.Name)
		}
	}
	list := d.localModelPresets()
	for i, old := range list {
		if old.Name != p.Name {
			continue
		}
		if oldName == "" {
			return localModelPreset{}, fmt.Errorf("a model preset named %q already exists", p.Name)
		}
		list[i] = p
		d.storeLocalModelPresets(list)
		return p, nil
	}
	d.storeLocalModelPresets(append(list, p))
	return p, nil
}

func (d *desk) removeLocalModelPreset(name string) {
	var keep []localModelPreset
	for _, p := range d.localModelPresets() {
		if p.Name != name {
			keep = append(keep, p)
		}
	}
	d.storeLocalModelPresets(keep)
}

func (d *desk) localPresetPanel(done func()) *fyne.Container {
	box := container.NewVBox(boldLabel("Saved model presets"))
	presets := d.localModelPresets()
	if len(presets) == 0 {
		box.Add(caption("Create a preset when setting up a new topic with a local model."))
	}
	for _, p := range presets {
		info := widget.NewLabel(p.Name + " · " + p.Model + " · " + p.URL)
		info.Truncation = fyne.TextTruncateEllipsis
		edit := widget.NewButtonWithIcon("Edit", theme.DocumentCreateIcon(), func() {
			d.localPresetDialog(p, true, func(localModelPreset) { done() })
		})
		remove := widget.NewButtonWithIcon("Remove", theme.DeleteIcon(), func() {
			d.removeLocalModelPreset(p.Name)
			done()
		})
		edit.Importance, remove.Importance = widget.LowImportance, widget.LowImportance
		box.Add(container.NewBorder(nil, nil, nil, container.NewHBox(edit, remove), info))
	}
	return box
}

func (d *desk) localPresetDialog(preset localModelPreset, editing bool, done func(localModelPreset)) {
	name, addr, key := widget.NewEntry(), widget.NewEntry(), widget.NewPasswordEntry()
	model, window, executable := widget.NewEntry(), widget.NewEntry(), widget.NewEntry()
	args := widget.NewMultiLineEntry()
	args.SetMinRowsVisible(2)
	name.SetPlaceHolder("my-model")
	addr.SetPlaceHolder("http://127.0.0.1:8080")
	key.SetPlaceHolder("Optional")
	window.SetPlaceHolder("Optional, in tokens")
	executable.SetPlaceHolder("Leave blank to connect to a running server")
	args.SetPlaceHolder(`["--model", "/path/to/model.gguf"]`)
	name.SetText(preset.Name)
	addr.SetText(preset.URL)
	key.SetText(preset.Key)
	model.SetText(preset.Model)
	executable.SetText(preset.Executable)
	if preset.Window > 0 {
		window.SetText(strconv.Itoa(preset.Window))
	}
	if len(preset.Args) > 0 {
		body, _ := json.Marshal(preset.Args)
		args.SetText(string(body))
	}
	oldName := ""
	if editing {
		oldName = preset.Name
		name.Disable()
	} else {
		model.Disable()
	}
	form := widget.NewForm(
		widget.NewFormItem("Name", name),
		widget.NewFormItem("Server URL", addr),
		widget.NewFormItem("API key", key),
		widget.NewFormItem("Model ID", model),
		widget.NewFormItem("Context window", window),
		widget.NewFormItem("Server executable", executable),
		widget.NewFormItem("Arguments (JSON)", args),
	)
	msg := widget.NewLabel("")
	msg.Importance = widget.DangerImportance
	msg.Wrapping = fyne.TextWrapWord
	msg.Hide()
	var dlg *dialog.CustomDialog
	form.OnCancel = func() { dlg.Hide() }
	form.OnSubmit = func() {
		parsedArgs, err := parseLocalPresetArgs(args.Text)
		if err != nil {
			msg.SetText(err.Error())
			msg.Show()
			return
		}
		n := 0
		if s := strings.TrimSpace(window.Text); s != "" {
			n, err = strconv.Atoi(s)
			if err != nil {
				msg.SetText("Enter the context window as a whole number of tokens.")
				msg.Show()
				return
			}
		}
		p := localModelPreset{Name: name.Text, URL: addr.Text, Key: key.Text, Model: model.Text,
			Executable: executable.Text, Window: n, Args: parsedArgs}
		saved, err := d.saveLocalModelPreset(oldName, p)
		if err != nil {
			msg.SetText(err.Error())
			msg.Show()
			return
		}
		dlg.Hide()
		done(saved)
	}
	form.SubmitText, form.CancelText = "Save and start topic", "Cancel"
	if editing {
		form.SubmitText = "Save"
	}
	dlg = dialog.NewCustomWithoutButtons("Model preset", container.NewVBox(form, msg), d.win)
	dlg.Resize(fyne.NewSize(620, 510))
	dlg.Show()
}
