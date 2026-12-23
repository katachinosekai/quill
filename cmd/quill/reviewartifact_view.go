package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/artifactreview"
)

type reviewArtifactView struct {
	d                             *desk
	source                        *deskSession
	original, workspace           string
	window                        fyne.Window
	paths, patch, tests, question *widget.Entry
	preview, reply, status        *widget.Label
	tabs                          *container.AppTabs
	previewTab, replyTab          *container.TabItem
	send, copyReply               *widget.Button
	bundle                        reviewArtifactBundle
	scope                         reviewArtifactScope
	profile                       string
	cancel                        context.CancelFunc
	closed, running               bool
}

func (d *desk) reviewArtifactScopes() map[string]reviewArtifactScope {
	scopes := make(map[string]reviewArtifactScope)
	_ = json.Unmarshal([]byte(d.app.Preferences().String(reviewArtifactScopePref)), &scopes)
	if scopes == nil {
		return make(map[string]reviewArtifactScope)
	}
	return scopes
}

func (d *desk) saveReviewArtifactScope(id string, grant reviewArtifactScope) {
	scopes := d.reviewArtifactScopes()
	if grant.Bundle == "" {
		delete(scopes, id)
	} else {
		scopes[id] = grant
	}
	raw, _ := json.Marshal(scopes)
	d.app.Preferences().SetString(reviewArtifactScopePref, string(raw))
}

func (d *desk) canReviewArtifact(source *deskSession) bool {
	return runtime.GOOS == "linux" && d.app != nil && source != nil && d.sessions[source.id] == source &&
		!isHiddenSession(source) && source.remote == nil && source.agentHandoff == nil && !source.restartActive && !source.stopping && filepath.IsAbs(source.cwd)
}

func (d *desk) showReviewArtifact(source *deskSession, patch string) {
	if !d.canReviewArtifact(source) {
		return
	}
	if existing := d.artifactReviews[source.id]; existing != nil {
		existing.window.RequestFocus()
		if patch != "" && !existing.running {
			existing.patch.SetText(patch)
			existing.tabs.SelectIndex(0)
		}
		return
	}
	workspace, err := filepath.EvalSymlinks(source.cwd)
	if err != nil {
		dialog.ShowError(err, d.win)
		return
	}
	v := &reviewArtifactView{d: d, source: source, original: source.cwd, workspace: workspace}
	if d.artifactReviews == nil {
		d.artifactReviews = make(map[string]*reviewArtifactView)
	}
	d.artifactReviews[source.id] = v
	v.show(patch)
}

func (v *reviewArtifactView) validSource() bool {
	if v.closed || !v.d.canReviewArtifact(v.source) || v.source.cwd != v.original {
		return false
	}
	resolved, err := filepath.EvalSymlinks(v.original)
	return err == nil && resolved == v.workspace
}

func (v *reviewArtifactView) show(patch string) {
	v.window = v.d.app.NewWindow("Artifact review")
	v.window.Resize(fyne.NewSize(830, 660))
	v.window.SetOnClosed(func() {
		v.closed = true
		delete(v.d.artifactReviews, v.source.id)
		if v.cancel != nil {
			v.cancel()
		}
	})
	v.paths = widget.NewMultiLineEntry()
	v.paths.SetPlaceHolder("One workspace-relative file path per line")
	v.patch = widget.NewMultiLineEntry()
	v.patch.SetPlaceHolder("Paste a selected diff or open this from Review changes")
	v.patch.SetText(patch)
	v.tests = widget.NewMultiLineEntry()
	v.tests.SetPlaceHolder("Paste the test output you want reviewed")
	v.question = widget.NewMultiLineEntry()
	v.question.SetPlaceHolder("Describe what the reviewer should check")
	for _, entry := range []*widget.Entry{v.paths, v.patch, v.tests, v.question} {
		entry.SetMinRowsVisible(2)
		entry.OnChanged = func(string) { v.invalidatePreview() }
	}
	v.reply = inspectorText("Send a confirmed artifact to see the review here.")
	v.preview = inspectorText("")
	v.preview.TextStyle.Monospace = true
	v.status = inspectorText("")
	v.showPolicy()
	v.send = widget.NewButton("Grant and send once", v.submit)
	v.send.Disable()
	selectContent := container.NewVBox(
		inspectorText("Source workspace\n"+v.workspace),
		inspectorText("Choose the text to send. The isolated reviewer receives only the confirmed bundle. It has an empty, read-only workspace and no access to this tab's conversation or shared memory."),
		widget.NewForm(widget.NewFormItem("Review request", v.question), widget.NewFormItem("Files", v.paths), widget.NewFormItem("Patch", v.patch), widget.NewFormItem("Test evidence", v.tests)),
		container.NewHBox(widget.NewButton("Sign in to isolated ChatGPT", v.signIn), widget.NewButton("Preview exact bundle", v.capture)),
	)
	v.previewTab = container.NewTabItem("Preview", container.NewBorder(nil, v.send, nil, nil, container.NewScroll(v.preview)))
	v.copyReply = widget.NewButton("Copy review", func() { v.d.app.Clipboard().SetContent(v.reply.Text) })
	v.copyReply.Disable()
	v.replyTab = container.NewTabItem("Review", container.NewBorder(nil, v.copyReply, nil, nil, container.NewVScroll(v.reply)))
	v.tabs = container.NewAppTabs(container.NewTabItem("Select", container.NewVScroll(selectContent)), v.previewTab, v.replyTab)
	policy := container.NewBorder(nil, nil, nil, widget.NewButton("Revoke grant", v.revoke), v.status)
	v.window.SetContent(container.NewBorder(policy, nil, nil, nil, v.tabs))
	v.window.Show()
}

func (v *reviewArtifactView) showPolicy() {
	grant := v.d.reviewArtifactScopes()[v.source.id]
	if grant.Bundle == "" {
		v.status.SetText("Local only. Each online review needs a new, exact grant.")
		return
	}
	v.status.SetText(fmt.Sprintf("Last grant: %s · account %.12s · bundle %.12s. Further sends require confirmation.", grant.Recipient, grant.Account, grant.Bundle))
}

func (v *reviewArtifactView) invalidatePreview() {
	v.bundle, v.scope = reviewArtifactBundle{}, reviewArtifactScope{}
	v.preview.SetText("Preview the selection again to grant access.")
	v.send.Disable()
}

func (v *reviewArtifactView) signIn() {
	if !v.validSource() || v.running {
		return
	}
	v.invalidatePreview()
	prefs := v.d.app.Preferences()
	profile := prefs.String(reviewArtifactProfilePref)
	if _, err := openReviewArtifactProfile(profile); err != nil {
		storage, err := reviewArtifactStorage()
		if err != nil {
			dialog.ShowError(err, v.window)
			return
		}
		w, err := artifactreview.New(storage)
		if err != nil {
			dialog.ShowError(err, v.window)
			return
		}
		profile = w.Root
		prefs.SetString(reviewArtifactProfilePref, profile)
	}
	v.openReviewArtifactSignIn(profile)
}

func (v *reviewArtifactView) capture() {
	if !v.validSource() || v.running {
		return
	}
	v.invalidatePreview()
	storage, err := reviewArtifactStorage()
	if err != nil {
		dialog.ShowError(err, v.window)
		return
	}
	if canonical, err := filepath.EvalSymlinks(storage); err == nil {
		storage = canonical
	}
	bundle, err := captureReviewArtifact(v.workspace, v.paths.Text, v.patch.Text, v.tests.Text, strings.TrimSpace(v.question.Text), storage)
	if err != nil {
		dialog.ShowError(err, v.window)
		return
	}
	v.bundle = bundle
	provider, providerErr := reviewArtifactProvider(v.workspace)
	v.profile = v.d.app.Preferences().String(reviewArtifactProfilePref)
	login, loginErr := openReviewArtifactLogin(v.profile)
	recipientStatus := "Sign in before sending"
	if providerErr != nil {
		recipientStatus = providerErr.Error()
	} else if loginErr == nil {
		v.scope = reviewArtifactScope{v.source.id, v.workspace, reviewArtifactRecipient, login.account, reviewArtifactRuntimeID(provider), bundle.digest}
		if verifyReviewArtifactGrant(bundle, v.scope, v.scope) == nil {
			recipientStatus = "Account " + login.account[:12]
			v.send.Enable()
		} else {
			recipientStatus = "The Codex runtime could not be identified"
		}
	}
	v.preview.SetText(fmt.Sprintf("Recipient  %s\n%s\nBundle SHA-256  %s\n\n%s", reviewArtifactRecipient, recipientStatus, bundle.digest, bundle.payload))
	v.tabs.Select(v.previewTab)
}

func (v *reviewArtifactView) submit() {
	if !v.validSource() || v.running || verifyReviewArtifactGrant(v.bundle, v.scope, v.scope) != nil {
		v.invalidatePreview()
		return
	}
	if v.d.app.Preferences().String(reviewArtifactProfilePref) != v.profile {
		v.invalidatePreview()
		return
	}
	bundle, scope, profile := v.bundle, v.scope, v.profile
	v.d.saveReviewArtifactScope(v.source.id, scope)
	grant := v.d.reviewArtifactScopes()[v.source.id]
	v.invalidatePreview()
	v.showPolicy()
	v.running = true
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	v.cancel = cancel
	v.copyReply.Disable()
	v.reply.SetText("Waiting for the isolated ChatGPT review…")
	v.tabs.Select(v.replyTab)
	go func() {
		defer cancel()
		reply, err := runReviewArtifact(ctx, bundle, grant, scope, profile)
		v.d.do(func() {
			v.running, v.cancel = false, nil
			if !v.validSource() || v.d.reviewArtifactScopes()[v.source.id] != grant {
				return
			}
			if err != nil {
				v.reply.SetText(err.Error())
			} else {
				v.reply.SetText(reply)
				v.copyReply.Enable()
			}
		})
	}()
}

func (v *reviewArtifactView) revoke() {
	v.d.saveReviewArtifactScope(v.source.id, reviewArtifactScope{})
	if v.cancel != nil {
		v.cancel()
	}
	v.invalidatePreview()
	v.showPolicy()
	v.copyReply.Disable()
	v.reply.SetText("Grant revoked. ChatGPT may retain text already delivered.")
}
