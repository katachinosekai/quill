package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/katachinosekai/quill/internal/chat"
	"github.com/katachinosekai/quill/internal/localserver"
	"github.com/katachinosekai/quill/internal/session"
)

const localPresetStartup = 2 * time.Minute

func (d *desk) localPreset(model string) (localModelPreset, bool) {
	if !strings.HasPrefix(model, session.ServerPrefix+"preset-") {
		return localModelPreset{}, false
	}
	for _, p := range d.localModelPresets() {
		if p.modelID() == model {
			return p, true
		}
	}
	return localModelPreset{}, false
}

// acquireLocalPreset keeps discovery and a potentially long model load off the
// UI thread. Closing the progress dialog abandons only this session's request.
func (d *desk) acquireLocalPreset(p localModelPreset, done func(*localserver.Lease, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), localPresetStartup)
	progress := dialog.NewCustom("Starting "+p.Name, "Cancel", widget.NewProgressBarInfinite(), d.win)
	progress.SetOnClosed(cancel)
	progress.Show()
	config := localserver.Config{
		URL: p.URL, Model: p.Model, APIKey: p.Key,
		Executable: p.Executable, Args: p.Args,
	}
	go func() {
		lease, err := d.localLauncher.Acquire(ctx, config)
		d.do(func() {
			cancelled := errors.Is(ctx.Err(), context.Canceled)
			progress.Hide()
			cancel()
			if cancelled {
				if lease != nil {
					lease.Release()
				}
				done(nil, context.Canceled)
				return
			}
			done(lease, err)
		})
	}()
}

func (d *desk) startPresetSession(p localModelPreset) {
	cwd := d.newSessionCwd()
	d.acquireLocalPreset(p, func(lease *localserver.Lease, err error) {
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				dialog.ShowError(fmt.Errorf("could not start %s: %w", p.Name, err), d.win)
			}
			return
		}
		if current, ok := d.localPreset(p.modelID()); !ok || !sameLocalPreset(current, p) {
			lease.Release()
			return
		}
		s := d.createSession(cwd, p.modelID(), "default")
		s.setPresetLease(p.modelID(), lease)
		if err := d.ensureProcess(s); err != nil {
			s.releasePreparedPreset()
			d.chatFor(s, []*chat.Item{s.conv.AddError("Could not start " + s.engineName() + ": " + err.Error())})
		}
		d.updateChrome()
	})
}

func sameLocalPreset(left, right localModelPreset) bool {
	return left.URL == right.URL && left.Key == right.Key && left.Executable == right.Executable &&
		left.Window == right.Window && slices.Equal(left.Args, right.Args)
}

func (s *deskSession) setPresetLease(model string, lease *localserver.Lease) {
	s.releasePreparedPreset()
	s.presetLease, s.presetLeaseModel, s.presetLeaseProc = lease, model, nil
}

func (s *deskSession) releasePreparedPreset() {
	if s.presetLease != nil && s.presetLeaseProc == nil {
		s.presetLease.Release()
		s.presetLease = nil
	}
}

func (s *deskSession) presetReady() bool {
	return s.presetLease != nil && s.presetLeaseModel == s.model &&
		(s.presetLeaseProc == nil || !s.presetLeaseProc.Exited()) && s.presetLease.Alive()
}

// The process, rather than the tab, holds the reference. Quill can close a
// visible tab while the session is still doing work in the background.
func (d *desk) bindPresetLease(s *deskSession, p *session.Process) {
	if !s.presetReady() || s.presetLeaseProc == p {
		return
	}
	s.presetLeaseProc = p
	lease := s.presetLease
	go func() {
		<-p.Done()
		lease.Release()
		d.do(func() {
			if s.presetLease == lease {
				s.presetLease = nil
				s.presetLeaseProc = nil
			}
		})
	}()
}

// prepareExistingPreset asynchronously reloads a preset when a saved session
// is resumed or receives another user turn after its server was unloaded.
func (d *desk) prepareExistingPreset(s *deskSession, ready func()) bool {
	p, ok := d.localPreset(s.model)
	if !ok || s.codex || s.remote != nil || s.presetReady() {
		return false
	}
	if s.presetStarting {
		return true
	}
	s.presetStarting = true
	d.acquireLocalPreset(p, func(lease *localserver.Lease, err error) {
		s.presetStarting = false
		current, found := d.localPreset(s.model)
		if d.sessions[s.id] != s || !found || current.modelID() != p.modelID() || !sameLocalPreset(current, p) {
			if lease != nil {
				lease.Release()
			}
			return
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				d.chatFor(s, []*chat.Item{s.conv.AddError(fmt.Sprintf("Could not start %s: %v", p.Name, err))})
			}
			return
		}
		s.setPresetLease(p.modelID(), lease)
		if s.running() {
			d.bindPresetLease(s, s.proc)
		}
		ready()
		if !s.running() {
			s.releasePreparedPreset()
		}
	})
	return true
}
