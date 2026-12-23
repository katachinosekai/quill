package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/localagent"
	"github.com/katachinosekai/quill/internal/localmcp"
	"github.com/katachinosekai/quill/internal/session"
)

const prefDirectLocalMCP = "directLocalMCP"

func (d *desk) directMCPPreference() map[string][]localmcp.Config {
	prefs := make(map[string][]localmcp.Config)
	if raw := d.app.Preferences().String(prefDirectLocalMCP); raw != "" {
		if err := json.Unmarshal([]byte(raw), &prefs); err != nil || prefs == nil {
			return make(map[string][]localmcp.Config)
		}
	}
	return prefs
}

func (d *desk) canConfigureDirectMCP(s *deskSession) bool {
	return s != nil && d.sessions[s.id] == s && session.DirectLocalModel(s.model) && s.remote == nil
}

func (d *desk) saveDirectMCP(s *deskSession, config []localmcp.Config) error {
	if !d.canConfigureDirectMCP(s) {
		return errors.New("the Direct local session is no longer available")
	}
	prefs := d.directMCPPreference()
	if len(config) == 0 {
		delete(prefs, s.id)
	} else {
		if len(config) > 8 {
			return errors.New("configure at most eight MCP servers for this session")
		}
		seen := make(map[string]bool)
		for _, server := range config {
			if err := server.Validate(); err != nil {
				return err
			}
			if name := strings.ToLower(server.Name); seen[name] {
				return errors.New("each server needs a unique name")
			} else {
				seen[name] = true
			}
		}
		prefs[s.id] = config
	}
	raw, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	d.app.Preferences().SetString(prefDirectLocalMCP, string(raw))
	return nil
}

func (d *desk) showDirectMCP(s *deskSession) {
	if !d.canConfigureDirectMCP(s) {
		return
	}
	list := container.NewVBox()
	var refresh func()
	refresh = func() {
		list.Objects = nil
		for i, server := range d.directMCPPreference()[s.id] {
			i, server := i, server
			remove := widget.NewButton("Remove", func() {
				items := d.directMCPPreference()[s.id]
				if i >= len(items) || items[i].Name != server.Name {
					refresh()
					return
				}
				items = append(items[:i:i], items[i+1:]...)
				if err := d.saveDirectMCP(s, items); err != nil {
					dialog.ShowError(err, d.win)
					return
				}
				refresh()
			})
			list.Add(container.NewBorder(nil, nil, nil, remove, widget.NewLabel(server.Name)))
		}
		if len(list.Objects) == 0 {
			list.Add(widget.NewLabel("No servers configured for this session."))
		}
		list.Refresh()
	}
	refresh()
	note := inspectorText("Configured servers connect when this Direct local process starts. Restart a running session to apply changes. Tool calls require Quill approval.")
	add := widget.NewButton("Add server…", func() { d.addDirectMCP(s, refresh) })
	body := container.NewBorder(note, add, nil, nil, container.NewVScroll(list))
	popup := dialog.NewCustom("Direct local MCP servers", "Close", body, d.win)
	popup.Resize(fyne.NewSize(560, 340))
	popup.Show()
}

func (d *desk) addDirectMCP(s *deskSession, refresh func()) {
	name, endpoint, token := widget.NewEntry(), widget.NewEntry(), widget.NewEntry()
	cmd, args, env := widget.NewEntry(), widget.NewEntry(), widget.NewEntry()
	endpoint.SetPlaceHolder("https://example.org/mcp or http://127.0.0.1:PORT/mcp")
	cmd.SetPlaceHolder("Absolute executable path")
	args.SetPlaceHolder(`["--flag", "value"]`)
	kind := widget.NewSelect([]string{"HTTP", "stdio"}, nil)
	fields := []*widget.FormItem{
		widget.NewFormItem("Name", name), widget.NewFormItem("Transport", kind),
		widget.NewFormItem("HTTP endpoint", endpoint), widget.NewFormItem("Token variable", token),
		widget.NewFormItem("Executable", cmd), widget.NewFormItem("Arguments as JSON", args),
		widget.NewFormItem("Environment names", env),
	}
	httpRows := fields[2:4]
	stdioRows := fields[4:]
	kind.OnChanged = func(mode string) {
		for _, row := range httpRows {
			if mode == "HTTP" {
				row.Widget.Show()
			} else {
				row.Widget.Hide()
			}
		}
		for _, row := range stdioRows {
			if mode == "stdio" {
				row.Widget.Show()
			} else {
				row.Widget.Hide()
			}
		}
	}
	kind.SetSelected("HTTP")
	form := dialog.NewForm("Add a trusted MCP server", "Save and enable", "Cancel", fields, func(ok bool) {
		if !ok {
			return
		}
		server := localmcp.Config{Name: strings.TrimSpace(name.Text)}
		if kind.Selected == "HTTP" {
			server.URL, server.TokenEnv = strings.TrimSpace(endpoint.Text), strings.TrimSpace(token.Text)
		} else {
			server.Command, server.Env = strings.TrimSpace(cmd.Text), strings.Fields(env.Text)
			if text := strings.TrimSpace(args.Text); text != "" {
				if err := json.Unmarshal([]byte(text), &server.Args); err != nil {
					dialog.ShowError(errors.New("enter arguments as an array of strings"), d.win)
					return
				}
			}
		}
		save := func() {
			if err := d.saveDirectMCP(s, append(d.directMCPPreference()[s.id], server)); err != nil {
				dialog.ShowError(err, d.win)
				return
			}
			refresh()
		}
		if err := server.Validate(); err != nil {
			dialog.ShowError(err, d.win)
			return
		}
		if server.Command != "" {
			dialog.ShowConfirm("Allow this MCP executable?", "This program runs with your desktop account when this Direct local session starts. Enable only a command you trust.", func(ok bool) {
				if ok {
					save()
				}
			}, d.win)
			return
		}
		save()
	}, d.win)
	form.Resize(fyne.NewSize(600, 340))
	form.Show()
}

func localMCPToolName(server, tool string) string {
	full := "mcp__" + server + "__" + tool
	name := strings.ReplaceAll(full, ".", "_")
	if name != full || len(name) > 64 {
		hash := sha256.Sum256([]byte(full))
		name = fmt.Sprintf("%s_%x", name[:min(48, len(name))], hash[:6])
	}
	return name
}

// Servers are explicitly enabled by the user. Discovery failures leave the other
// tools available and report only server names, never URLs, keys, or raw errors.
func connectDirectMCP(launch *directLocalLaunch, out io.Writer) func() {
	var clients []*localmcp.Client
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	enc := json.NewEncoder(out)
	for _, cfg := range launch.MCP {
		client, err := localmcp.Open(ctx, launch.Engine.Cwd, cfg)
		if err == nil {
			var tools []localmcp.Tool
			tools, err = client.Tools(ctx)
			if err == nil {
				clients = append(clients, client)
				for _, tool := range tools {
					toolName := tool.Name
					launch.Engine.Tools = append(launch.Engine.Tools, localagent.Tool{
						Name: localMCPToolName(cfg.Name, tool.Name), Description: tool.Description, InputSchema: tool.InputSchema,
						Deferred: true,
						Run: func(ctx context.Context, args json.RawMessage) (string, error) {
							return client.Call(ctx, toolName, args)
						},
					})
				}
				continue
			}
			client.Close()
		}
		if cfg.Validate() == nil {
			_ = enc.Encode(map[string]string{"type": "system", "subtype": "direct_local_mcp_unavailable", "result": "Direct local could not load MCP server " + cfg.Name + "."})
		}
	}
	return func() {
		for _, client := range clients {
			client.Close()
		}
	}
}
