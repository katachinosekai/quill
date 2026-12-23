package main

import (
	"path/filepath"

	"github.com/katachinosekai/quill/internal/codex"
	"github.com/katachinosekai/quill/internal/session"
	"github.com/katachinosekai/quill/internal/transcript"
)

const legacyLocalResumeNotice = "This transcript uses the legacy local backend. Choose Migrate to Direct local… from the backend menu, or start a fresh Direct local tab."

func legacyLocalModel(model string) bool {
	return session.LegacyLocalModel(model)
}

// Normalize only at new-session entry points. Restored sessions retain their
// route so their history never enters a different backend as a side effect.
func newSessionLocalRoute(model string) string {
	if !session.DirectLocalModel(model) && session.LocalModel(model) != "" {
		return directLocalRoute(model)
	}
	return model
}

func historicalLocalRoute(model string) string {
	if legacyLocalModel(model) {
		return model
	}
	// The legacy Claude log often contains only the provider's model ID.
	// That ID alone cannot identify the original server or account.
	return session.LegacyLocalUnknownPrefix + model
}

func (d *desk) legacyTranscriptRoute(id string, info transcript.Info) string {
	if info.Entrypoint == transcript.DirectLocalEntrypoint || info.Entrypoint == codex.Entrypoint {
		return ""
	}
	model := info.LegacyLocalModel
	settings := d.org.TopicSessions[d.org.Kmem[id]]
	// A topic's saved route can identify the original server when its
	// folder and model agree with the historical transcript.
	if !settings.Codex && legacyLocalModel(settings.Model) &&
		filepath.IsAbs(info.Cwd) && filepath.IsAbs(settings.Cwd) && filepath.Clean(info.Cwd) == filepath.Clean(settings.Cwd) &&
		(model == "" || model == session.LocalModel(settings.Model)) {
		return settings.Model
	}
	if model != "" {
		return historicalLocalRoute(model)
	}
	return ""
}

func legacyLocalNeedsMigration(s *deskSession) bool {
	if s == nil || s.codex || !legacyLocalModel(s.model) {
		return false
	}
	if s.remote != nil {
		switch s.status() {
		case stRunning, stWaiting, stIdle:
			return false
		default:
			return true
		}
	}
	return !s.running() || s.stopping
}
