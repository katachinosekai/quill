package main

import (
	"strings"
	"time"

	"github.com/katachinosekai/quill/internal/chat"
	"github.com/katachinosekai/quill/internal/protocol"
	"github.com/katachinosekai/quill/internal/session"
	"github.com/katachinosekai/quill/internal/transcript"
)

type sessMeta struct {
	CodexEffort       string          `json:"codexEffort,omitempty"`
	CodexDefaultModel string          `json:"codexDefaultModel,omitempty"`
	Codex             bool            `json:"codex,omitempty"`
	Cwd               string          `json:"cwd"`
	Model             string          `json:"model"`
	Mode              string          `json:"mode"`
	Persisted         bool            `json:"persisted"`
	KmemNew           bool            `json:"kmemNew,omitempty"`
	KmemPick          bool            `json:"kmemPick,omitempty"`
	RotateAsk         int             `json:"rotateAsk,omitempty"`
	RotateTried       int             `json:"rotateTried,omitempty"`
	LastClaude        string          `json:"lastClaude,omitempty"`
	RestoreMode       string          `json:"restoreMode,omitempty"`
	RetryCmd          string          `json:"retryCmd,omitempty"`
	RetryRules        []protocol.Rule `json:"retryRules,omitempty"`
	RetryDest         string          `json:"retryDest,omitempty"`
	CompactFrom       string          `json:"compactFrom,omitempty"`
	KmemSave          *savedKmem      `json:"kmemSave,omitempty"`
	RotateNo          bool            `json:"rotateNo,omitempty"`
	Chrome            string          `json:"chrome,omitempty"`
	AddDirs           []string        `json:"addDirs,omitempty"`
	Hidden            bool            `json:"hidden,omitempty"` // a hidden session (hidden.go)
	Role              string          `json:"role,omitempty"`   // its hidden role; "" = kmem (older files)
	ResumeAt          string          `json:"resumeAt,omitempty"`
	ForkOf            string          `json:"forkOf,omitempty"`

	ProviderRecovery *savedProviderRecovery `json:"providerRecovery,omitempty"`
}

type savedKmem struct {
	Name  string    `json:"name"`
	Asked time.Time `json:"asked"`
	Spare int       `json:"spare"`
	End   bool      `json:"end,omitempty"`
}

func (d *desk) saveSessions(st *restoreState) {
	for id, s := range d.sessions {
		if s.remote != nil {
			continue
		}
		m := sessMeta{Codex: s.codex, CodexEffort: s.codexEffort, CodexDefaultModel: s.codexDefaultModel, Cwd: s.cwd, Model: s.model, Mode: s.mode, Persisted: s.persisted, KmemNew: s.kmemNew, KmemPick: s.pickPending,
			RotateAsk: s.rotateAsk, RotateTried: s.rotateTried, LastClaude: s.lastClaude, RestoreMode: s.restoreMode,
			RetryCmd: s.retryCmd, RetryRules: s.retryRules, RetryDest: s.retryDest, CompactFrom: s.compactFrom, RotateNo: s.rotateNo,
			Chrome: s.chrome, AddDirs: s.addDirs, ResumeAt: s.resumeAt, ForkOf: s.forkOf}
		m.Hidden, m.Role = handedRole(s)
		m.ProviderRecovery = s.providerRecovery.saveDraft()
		if ks := s.kmemSave; ks != nil {
			m.KmemSave = &savedKmem{Name: ks.name, Asked: ks.asked, Spare: ks.spare, End: ks.end}
		}
		if st.Meta == nil {
			st.Meta = map[string]sessMeta{}
		}
		st.Meta[id] = m
	}
	for id, text := range d.strip.drafts {
		if text == "" || strings.HasPrefix(id, remotePrefix) {
			continue
		}
		if st.Drafts == nil {
			st.Drafts = map[string]string{}
		}
		st.Drafts[id] = text
		if c, ok := d.strip.carets[id]; ok {
			if st.Carets == nil {
				st.Carets = map[string]caretPos{}
			}
			st.Carets[id] = c
		}
	}
}

func (d *desk) restoreSessions(st *restoreState) {
	for id, m := range st.Meta {
		s := d.session(id)
		if s == nil {
			if (m.Persisted && !m.Codex && !session.DirectLocalModel(m.Model)) || m.Cwd == "" {
				continue
			}
			s = &deskSession{id: id, cwd: m.Cwd, conv: chat.New(), loaded: true, created: time.Now()}
			d.sessions[id] = s
			d.created[id] = true
		}
		legacy := !s.codex && legacyLocalModel(s.model)
		s.codex = s.codex || m.Codex && !legacy
		s.codexEffort, s.codexDefaultModel = m.CodexEffort, m.CodexDefaultModel
		direct := session.DirectLocalModel(m.Model) && !legacy
		if direct {
			s.cwd, s.persisted = m.Cwd, m.Persisted
		}
		if (s.codex || direct) && len(st.CodexChats[id]) > 0 {
			if live, err := chat.RestoreLive(st.CodexChats[id]); err == nil {
				s.conv, s.loaded = live, true
				d.noteWindow(s)
			}
		}
		if m.Model != "" && (!legacy || legacyLocalModel(m.Model)) {
			s.model = m.Model
		}
		if m.Mode != "" {
			s.mode = m.Mode
		}
		s.kmemNew, s.rotateAsk, s.rotateTried, s.lastClaude = m.KmemNew, m.RotateAsk, m.RotateTried, m.LastClaude
		s.pickPending = m.KmemPick
		s.restoreMode, s.retryCmd, s.retryRules, s.retryDest = m.RestoreMode, m.RetryCmd, m.RetryRules, m.RetryDest
		s.compactFrom, s.rotateNo = m.CompactFrom, m.RotateNo
		s.chrome, s.addDirs, s.resumeAt, s.forkOf = m.Chrome, m.AddDirs, m.ResumeAt, m.ForkOf
		if k := m.KmemSave; k != nil {
			s.kmemSave = &kmemSave{name: k.Name, asked: k.Asked, spare: k.Spare, end: k.End}
		}
		s.providerRecovery.restoreDraft(m.ProviderRecovery)
		if m.Hidden {
			d.markHiddenAs(s, m.Role)
		}
	}
	for id, text := range st.Drafts {
		d.strip.keepDraft(id, text)
	}
	for id, c := range st.Carets {
		if d.strip.carets == nil {
			d.strip.carets = map[string]caretPos{}
		}
		d.strip.carets[id] = c
	}
}

func (d *desk) resumeInterrupted(st *restoreState) {
	for id, m := range st.Meta {
		s := d.session(id)
		if s == nil {
			continue
		}
		if m.CompactFrom != "" && !s.compacting {
			d.resumeCompaction(s, m.CompactFrom)
		}
		if s.kmemSave != nil && s.running() && !s.conv.Busy {
			d.kmemAfterTurn(s)
		}
	}
}

func (d *desk) resumeCompaction(ns *deskSession, oldID string) {
	path := ""
	if info, ok := d.infos[oldID]; ok {
		path = info.Path
	}
	conv := chat.New()
	if path != "" {
		if c, err := transcript.Load(path); err == nil && c != nil {
			conv = c
		}
	}
	title, _, _ := d.rowText(ns.id)
	d.compactInto(ns, oldID, path, title, conv)
}
