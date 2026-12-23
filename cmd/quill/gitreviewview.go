package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

func (d *desk) cmdDiff(s *deskSession) {
	if reason := d.gitReviewBlocker(s); reason != "" {
		dialog.ShowInformation("Review changes", reason, d.win)
		return
	}
	review := &gitReviewView{d: d, s: s, cwd: s.cwd}
	review.show()
}

func (d *desk) gitReviewBlocker(s *deskSession) string {
	switch {
	case s == nil || d.sessions[s.id] != s:
		return "The session has closed."
	case s.remote != nil:
		return "Open review on the Desktop that owns this session."
	case s.agentHandoff != nil || s.restartActive || s.stopping:
		return "Git review is unavailable while the session is changing."
	case !filepath.IsAbs(s.cwd):
		return "The session workspace is unavailable."
	default:
		return ""
	}
}

type gitReviewView struct {
	d            *desk
	s            *deskSession
	cwd          string
	panel        *dialog.CustomDialog
	status       *widget.Label
	base, hunk   *widget.Select
	list         *widget.List
	patch        *widget.Label
	scroll       *container.Scroll
	comment      *widget.Entry
	add          *widget.Button
	online       *widget.Button
	repo         reviewRepo
	bases        []reviewBase
	files        []reviewFile
	selectedPath string
	closed       bool
	cancel       context.CancelFunc
	sequence     uint64
}

func (v *gitReviewView) show() {
	v.status = inspectorText("Loading changes…")
	v.base = widget.NewSelect(nil, v.selectBase)
	v.base.PlaceHolder = "Comparison base"
	v.hunk = widget.NewSelect(nil, nil)
	v.hunk.PlaceHolder = "Entire file"
	v.list = widget.NewList(func() int { return len(v.files) },
		func() fyne.CanvasObject {
			label := widget.NewLabel("")
			label.Truncation = fyne.TextTruncateEllipsis
			return label
		},
		func(i widget.ListItemID, row fyne.CanvasObject) {
			file := v.files[i]
			var states []string
			if file.staged != "" {
				states = append(states, "index "+file.staged)
			}
			if file.working != "" {
				states = append(states, "worktree "+file.working)
			}
			if file.untracked {
				states = append(states, "untracked")
			}
			row.(*widget.Label).SetText(reviewPathLabel(file.path) + "  ·  " + strings.Join(states, ", "))
		})
	v.list.OnSelected = v.selectFile
	v.patch = widget.NewLabel("Select a changed file.")
	v.patch.TextStyle.Monospace = true
	v.scroll = container.NewScroll(v.patch)
	v.comment = widget.NewMultiLineEntry()
	v.comment.SetMinRowsVisible(2)
	v.comment.SetPlaceHolder("Review feedback")
	v.add = widget.NewButton("Add to draft", v.appendFeedback)
	v.add.Disable()
	v.online = widget.NewButton("Use patch in artifact review…", func() {
		if v.selectedPath != "" && !v.closed && v.s.cwd == v.cwd && v.d.gitReviewBlocker(v.s) == "" {
			v.d.showReviewArtifact(v.s, v.patch.Text)
		}
	})
	v.online.Disable()
	if !v.d.canReviewArtifact(v.s) {
		v.online.Hide()
	}
	v.comment.OnChanged = func(string) { v.updateFeedback() }
	v.hunk.OnChanged = func(string) { v.updateFeedback() }
	v.base.Disable()

	left := container.NewBorder(v.base, nil, nil, nil, v.list)
	feedback := container.NewBorder(nil, container.NewHBox(v.hunk, v.add, v.online), nil, nil, v.comment)
	right := container.NewBorder(nil, feedback, nil, nil, v.scroll)
	split := container.NewHSplit(left, right)
	split.Offset = 0.33
	refresh := widget.NewButton("Refresh", v.refresh)
	body := container.NewBorder(container.NewBorder(nil, nil, nil, refresh, v.status), nil, nil, nil, split)
	v.panel = dialog.NewCustom("Review changes", "Close", body, v.d.win)
	v.panel.SetOnClosed(func() {
		v.closed = true
		if v.cancel != nil {
			v.cancel()
		}
	})
	v.panel.Resize(fyne.NewSize(940, 640))
	v.panel.Show()
	v.refresh()
}

func reviewPathLabel(path string) string {
	quoted := strconv.Quote(path)
	if quoted == "\""+path+"\"" {
		return path
	}
	return quoted
}

func (v *gitReviewView) begin() (context.Context, uint64, bool) {
	reason := v.d.gitReviewBlocker(v.s)
	if v.closed {
		return nil, 0, false
	}
	if reason != "" || v.s.cwd != v.cwd {
		v.status.SetText(firstNonEmpty(reason, "Workspace changed. Reopen review from the session."))
		return nil, 0, false
	}
	if v.cancel != nil {
		v.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), reviewTimeLimit)
	v.cancel = cancel
	v.sequence++
	return ctx, v.sequence, true
}

func (v *gitReviewView) accepts(sequence uint64) bool {
	return !v.closed && v.sequence == sequence && v.s.cwd == v.cwd && v.d.gitReviewBlocker(v.s) == ""
}

func (v *gitReviewView) resetFile() {
	v.selectedPath = ""
	v.online.Disable()
	v.hunk.SetOptions(nil)
	v.hunk.ClearSelected()
	v.hunk.Disable()
	v.patch.SetText("Select a changed file.")
	v.updateFeedback()
}

func (v *gitReviewView) clearList() {
	v.list.UnselectAll()
	v.files = nil
	v.list.Refresh()
	v.resetFile()
}

func (v *gitReviewView) refresh() {
	ctx, seq, ok := v.begin()
	if !ok {
		return
	}
	cancel, cwd, selectedBase := v.cancel, v.cwd, v.base.Selected
	v.clearList()
	v.base.Disable()
	v.status.SetText("Loading changes…")
	go func() {
		defer cancel()
		repo, bases, err := openReviewRepo(ctx, cwd)
		v.d.do(func() {
			if !v.accepts(seq) {
				return
			}
			if err != nil {
				v.status.SetText(err.Error())
				return
			}
			v.repo, v.bases = repo, bases
			options := make([]string, 0, len(bases))
			for _, base := range bases {
				options = append(options, base.label)
			}
			if !contains(options, selectedBase) {
				selectedBase = options[0]
			}
			v.base.SetOptions(options)
			v.base.Enable()
			v.base.SetSelected(selectedBase)
		})
	}()
}

func (v *gitReviewView) chosenBase() reviewBase {
	for _, base := range v.bases {
		if base.label == v.base.Selected {
			return base
		}
	}
	return reviewBase{}
}

func (v *gitReviewView) selectBase(_ string) {
	base := v.chosenBase()
	if base.label == "" {
		return
	}
	ctx, seq, ok := v.begin()
	if !ok {
		return
	}
	repo, cancel := v.repo, v.cancel
	v.clearList()
	v.status.SetText("Loading changes…")
	go func() {
		defer cancel()
		files, cut, err := repo.files(ctx, base)
		v.d.do(func() {
			if !v.accepts(seq) {
				return
			}
			if err != nil {
				v.status.SetText(err.Error())
				return
			}
			v.files = files
			v.list.Refresh()
			status := "No changes in this workspace."
			if len(files) > 0 {
				status = fmt.Sprintf("%d changed files · %s", len(files), tildePath(v.cwd))
			}
			if cut {
				status += " · File list limit reached."
			}
			v.status.SetText(status)
		})
	}()
}

func (v *gitReviewView) selectFile(id widget.ListItemID) {
	if id < 0 || id >= len(v.files) {
		return
	}
	ctx, seq, ok := v.begin()
	if !ok {
		return
	}
	file, base, repo, cancel := v.files[id], v.chosenBase(), v.repo, v.cancel
	v.resetFile()
	v.patch.SetText("Loading patch…")
	go func() {
		defer cancel()
		patch, err := repo.patch(ctx, base, file)
		v.d.do(func() {
			if !v.accepts(seq) {
				return
			}
			if err != nil {
				v.patch.SetText(err.Error())
			} else {
				v.selectedPath = file.path
				if patch != "" {
					v.online.Enable()
				}
				v.patch.SetText(patch)
				v.scroll.ScrollToTop()
				hunks := reviewHunks(patch)
				v.hunk.SetOptions(append([]string{"Entire file"}, hunks...))
				v.hunk.SetSelected("Entire file")
				if len(hunks) > 0 {
					v.hunk.Enable()
				}
			}
			v.updateFeedback()
		})
	}()
}

func reviewHunks(patch string) []string {
	var hunks []string
	layer := ""
	for line := range strings.SplitSeq(patch, "\n") {
		switch {
		case strings.HasSuffix(line, " → index"):
			layer = "Index"
		case line == "Unstaged · index → working tree":
			layer = "Worktree"
		case line == "Untracked · working tree":
			return hunks
		case layer != "" && strings.HasPrefix(line, "@@ "):
			ranges, _, _ := strings.Cut(strings.TrimPrefix(line, "@@ "), " @@")
			hunks = append(hunks, layer+" · "+ranges)
		}
	}
	return hunks
}

func (v *gitReviewView) updateFeedback() {
	if v.selectedPath == "" || strings.TrimSpace(v.comment.Text) == "" {
		v.add.Disable()
	} else {
		v.add.Enable()
	}
}

func (v *gitReviewView) appendFeedback() {
	if v.selectedPath == "" || strings.TrimSpace(v.comment.Text) == "" || v.s.cwd != v.cwd || v.d.gitReviewBlocker(v.s) != "" {
		return
	}
	path, err := filepath.Rel(v.repo.scope, v.selectedPath)
	if err != nil || !filepath.IsLocal(path) {
		return
	}
	ref := "Git review for " + strconv.Quote(path) + " (" + v.chosenBase().label + ")"
	if hunk := v.hunk.Selected; hunk != "" && hunk != "Entire file" {
		ref += " · " + hunk
	}
	v.d.appendGitReviewDraft(v.s, ref+"\n"+v.comment.Text)
	v.comment.SetText("")
	v.status.SetText("Feedback added to this session’s draft.")
}

func (d *desk) appendGitReviewDraft(s *deskSession, feedback string) {
	appendText := func(text string) string {
		if text == "" {
			return feedback
		}
		return text + "\n\n" + feedback
	}
	if s.qedit != nil {
		s.qedit.draft = appendText(s.qedit.draft)
		return
	}
	if a := d.assistOf(s); a != nil {
		if d.main.role != "" && d.targetSession(d.main.role) == s || a.input != nil {
			in := d.queueInputFor(s)
			in.SetText(appendText(in.Text))
			in.SetCursorTextOffset(len([]rune(in.Text)))
		}
		return
	}
	if (d.split() && d.paneFor(s) != nil || !d.split() && d.current == s) &&
		(d.main.role == "" || d.queueInputFor(s) != d.main.in) {
		in := d.queueInputFor(s)
		in.SetText(appendText(in.Text))
		in.SetCursorTextOffset(len([]rune(in.Text)))
		return
	}
	d.strip.keepDraft(s.id, appendText(d.strip.draft(s.id)))
}
