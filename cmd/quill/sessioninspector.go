package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/codex"
	"github.com/katachinosekai/quill/internal/session"
)

func desktopInspectorSection(name, arg string) (int, bool) {
	switch name {
	case "status":
		return 0, arg == ""
	case "context":
		return 1, arg == ""
	case "permissions":
		return 2, arg == ""
	case "mcp":
		return 3, arg == "" || arg == "verbose"
	default:
		return 0, false
	}
}

func (d *desk) inspectorOverview(s *deskSession) []string {
	title, _, _ := d.rowText(s.id)
	lines := []string{
		"Session (Quill): " + firstNonEmpty(title, firstNonEmpty(s.title, s.id)),
		"Chat ID (Quill): " + s.id,
		"Workspace (Quill): " + firstNonEmpty(s.cwd, "Unavailable"),
		"Status (Quill): " + firstNonEmpty(s.status().String(), "Not running"),
		"Backend (Quill): " + s.engineName(),
		"Model selection (Quill): " + firstNonEmpty(s.model, "Default"),
	}
	if s.conv != nil {
		lines = append(lines, "Model reported by provider: "+firstNonEmpty(s.conv.Stats.Model, firstNonEmpty(s.conv.Model, "Unavailable")))
	}
	if s.codex {
		lines = append(lines, "Collaboration mode selection (Quill): "+firstNonEmpty(s.mode, "Default"),
			"Reasoning effort selection (Quill): "+firstNonEmpty(s.codexEffort, "Default"))
	}
	if s.remote == nil {
		if s.codex {
			lines = append(lines, "Account limits (Codex): "+strings.Join(d.codexSessionLimitLines(), " · "))
		} else if !isLocal(s.model) {
			lines = append(lines, "Account usage (Claude Code): "+d.usageSummary())
		}
	}
	if topic := d.org.Kmem[s.id]; topic != "" {
		lines = append(lines, "kmem topic (Quill): "+topic)
	}
	if s.remote != nil || s.rcOn {
		lines = append(lines, "Remote Control (Quill): On")
	}
	if s.conv != nil && s.conv.Background() > 0 {
		lines = append(lines, fmt.Sprintf("Background tasks (provider events): %d", s.conv.Background()))
	}
	return lines
}

func inspectorContext(s *deskSession) string {
	if s.conv != nil {
		st := s.conv.Stats
		if measure := usageContext(st.ContextUsed, st.ContextMax); measure != "" {
			return "Provider-reported: " + measure
		}
	}
	return "No context measurement reported by the provider yet."
}

func inspectorPermissions(s *deskSession) []string {
	if s.remote != nil {
		return []string{"Effective policy: Available on the owning Desktop."}
	}
	if s.codex {
		lines := []string{"Effective sandbox and approval policy: Not reported by Codex."}
		if opts, ok := s.runningCodexOptions(); ok {
			lines = append(lines, "Sandbox requested at launch (Quill): "+firstNonEmpty(opts.Sandbox, "Provider configuration"))
		}
		return append(lines, "Native Codex approvals appear in the chat.")
	}
	if session.DirectLocalModel(s.model) {
		return []string{"Quill permission mode: " + firstNonEmpty(s.mode, "default"),
			"Each native tool request needs a response in chat.",
			directLocalBashUnavailable}
	}
	if isLocal(s.model) {
		return []string{"Effective provider permission mode: Unavailable."}
	}
	mode := "Unavailable"
	if s.conv != nil {
		mode = firstNonEmpty(s.conv.Mode, mode)
	}
	return []string{"Permission mode last reported by Claude Code: " + mode,
		"Native Claude Code approvals appear in the chat."}
}

func inspectorText(text string) *widget.Label {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	return label
}

func (d *desk) showSessionInspector(s *deskSession, section int, verbose bool) {
	var panel *dialog.CustomDialog
	providerBody := inspectorText("")
	refreshMCP := widget.NewButton("Refresh", nil)
	perms := container.NewVBox(inspectorText(strings.Join(inspectorPermissions(s), "\n")))
	if s.providerRecovery.draft != nil {
		perms.Add(widget.NewButton("Review session recovery…", func() {
			panel.Hide()
			d.offerRecoveryDraft(s)
		}))
	}
	if d.canReviewArtifact(s) {
		perms.Add(widget.NewButton("Review selected artifacts online…", func() {
			panel.Hide()
			d.showReviewArtifact(s, "")
		}))
	}
	mcpActions := container.NewHBox(refreshMCP)
	provider := container.NewBorder(mcpActions, nil, nil, nil, container.NewVScroll(providerBody))
	var closed, loaded bool
	var request uint64
	var cancel context.CancelFunc
	cwd := s.cwd
	canManage := func() bool {
		return d.sessions[s.id] == s && s.cwd == cwd && s.remote == nil &&
			s.agentHandoff == nil && !s.restartActive && !s.stopping
	}
	refreshMCP.OnTapped = func() {
		loaded = true
		request++
		if cancel != nil {
			cancel()
		}
		if s.remote != nil || d.sessions[s.id] != s {
			providerBody.SetText("MCP status is available on the owning Desktop.")
			return
		}
		if session.DirectLocalModel(s.model) {
			configs := d.directMCPPreference()[s.id]
			if len(configs) == 0 {
				providerBody.SetText("No MCP servers configured for this Direct local session.")
			} else {
				names := make([]string, 0, len(configs))
				for _, server := range configs {
					names = append(names, server.Name)
				}
				providerBody.SetText("Configured for this Direct local session\n\n" + strings.Join(names, "\n"))
			}
			return
		}
		if !s.running() || isLocal(s.model) {
			providerBody.SetText("No compatible running provider. Start the session and refresh.")
			return
		}
		ctx, cancelRequest := context.WithTimeout(context.Background(), 15*time.Second)
		cancel = cancelRequest
		seq, proc, isCodex, requestCwd := request, s.proc, s.codex, s.cwd
		providerBody.SetText("Loading MCP status from " + s.engineName() + "…")
		go func() {
			defer cancelRequest()
			lines, err := inspectorMCP(ctx, isCodex, verbose, proc.Control)
			d.do(func() {
				if closed || seq != request || d.sessions[s.id] != s || s.remote != nil ||
					s.proc != proc || s.codex != isCodex || s.cwd != requestCwd {
					return
				}
				switch {
				case err != nil:
					providerBody.SetText("The provider could not report MCP status. Refresh to retry.")
				case len(lines) == 0:
					providerBody.SetText("The provider reported no MCP servers.")
				default:
					providerBody.SetText(s.engineName() + " · live provider status\n\n" + strings.Join(lines, "\n"))
				}
			})
		}()
	}
	if d.canConfigureDirectMCP(s) {
		mcpActions.Add(widget.NewButton("Manage Direct local MCP servers", func() {
			if d.canConfigureDirectMCP(s) {
				panel.Hide()
				d.showDirectMCP(s)
			}
		}))
	}
	if d.canConfigureDirectExtension(s) {
		perms.Add(widget.NewButton("Manage Direct local extensions", func() {
			panel.Hide()
			d.showDirectExtension(s)
		}))
		perms.Add(widget.NewButton("Run a Direct local helper…", func() {
			panel.Hide()
			d.showDirectLocalHelper(s)
		}))
	}
	canManageClaude := func() bool {
		return canManage() && !s.codex && !isLocal(s.model)
	}
	if canManageClaude() {
		perms.Add(widget.NewButton("Manage Claude settings rules", func() {
			if canManageClaude() {
				panel.Hide()
				d.cmdPermissions(s)
			}
		}))
		mcpActions.Add(widget.NewButton("Manage Claude MCP servers", func() {
			if canManageClaude() {
				panel.Hide()
				d.cmdMCP(s)
			}
		}))
	}
	tabs := container.NewAppTabs(
		container.NewTabItem("Overview", container.NewVScroll(inspectorText(strings.Join(d.inspectorOverview(s), "\n")))),
		container.NewTabItem("Context", container.NewVScroll(inspectorText(inspectorContext(s)))),
		container.NewTabItem("Permissions", container.NewVScroll(perms)),
		container.NewTabItem("MCP", provider),
	)
	tabs.OnSelected = func(item *container.TabItem) {
		if item.Content == provider && !loaded {
			refreshMCP.OnTapped()
		}
	}
	tabs.SelectIndex(section)
	panel = dialog.NewCustom("Session inspector", "Close", tabs, d.win)
	panel.SetOnClosed(func() {
		closed = true
		if cancel != nil {
			cancel()
		}
	})
	panel.Resize(fyne.NewSize(700, 440))
	panel.Show()
}

func inspectorMCP(ctx context.Context, isCodex, verbose bool, control func(context.Context, map[string]any) (json.RawMessage, error)) ([]string, error) {
	if !isCodex {
		raw, err := control(ctx, map[string]any{"subtype": "mcp_status"})
		if err != nil {
			return nil, err
		}
		var response claudeMCPStatus
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
		var lines []string
		for _, server := range response.Servers {
			label := server.Name + " · " + firstNonEmpty(server.Status, "Status unavailable")
			if server.Scope != "" {
				label += " · " + server.Scope
			}
			lines = append(lines, label)
		}
		return lines, nil
	}
	req := map[string]any{"subtype": codex.MCPStatus}
	var lines []string
	seen := make(map[string]bool)
	for {
		raw, err := control(ctx, req)
		if err != nil {
			return nil, err
		}
		page, next, err := codexMCPStatusLines(verbose, raw)
		if err != nil {
			return nil, err
		}
		lines = append(lines, page...)
		if next == "" {
			return lines, nil
		}
		if seen[next] || len(seen) >= 50 {
			return append(lines, "More MCP results are unavailable."), nil
		}
		seen[next] = true
		req["cursor"] = next
	}
}

func (d *desk) codexSessionLimitLines() []string {
	windows, details := codexUsageWindows(d.codexAuth.snapshot.Limits)
	var lines []string
	for _, window := range windows {
		if window.reported {
			lines = append(lines, strings.TrimSpace(fmt.Sprintf("%s: %.0f%% used %s", window.label, 100*window.utilization, window.reset)))
		}
	}
	if len(lines) == 0 && details == "" {
		details = "No ChatGPT plan limits reported yet."
	}
	if details != "" {
		lines = append(lines, details)
	}
	return lines
}

func codexMCPStatusLines(verbose bool, raw json.RawMessage) ([]string, string, error) {
	var page struct {
		NextCursor string
		Data       []struct {
			Name, RuntimeStatus, AuthStatus string
			Tools                           map[string]json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, "", err
	}
	var lines []string
	for _, server := range page.Data {
		if server.Name == "" {
			continue
		}
		line := fmt.Sprintf("%s · %d tools", server.Name, len(server.Tools))
		for _, status := range []string{server.RuntimeStatus, server.AuthStatus} {
			if status != "" {
				line += " · " + status
			}
		}
		lines = append(lines, line)
		if verbose && len(server.Tools) != 0 {
			lines = append(lines, strings.Join(slices.Sorted(maps.Keys(server.Tools)), ", "))
		}
	}
	return lines, page.NextCursor, nil
}
