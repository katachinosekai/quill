package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/katachinosekai/quill/internal/session"
	"github.com/katachinosekai/quill/internal/transcript"
)

func TestDirectLocalNormalizesSavedNewSessionOnly(t *testing.T) {
	h := newHarness(t)
	h.ui(func() {
		const route = "ollama:my-saved-model"
		prefs := h.d.app.Preferences()
		prefs.SetString("newModel", route)
		prefs.SetString(prefNewMode, "acceptEdits")
		h.d.syncNewSessionSetting()
		if h.d.newSessSel.Selected != "Direct local: "+route || prefs.String("newModel") != route {
			t.Fatal("reading the old default did not preserve its selected server and model")
		}
		h.d.newClaudeSession()
		s := h.d.current
		if s.model != directLocalRoute(route) || s.mode != "default" {
			t.Fatalf("saved local choice opened %q in %q", s.model, s.mode)
		}
		opts, err := h.d.directLocalProcessOptions(s)
		if err != nil {
			t.Fatal(err)
		}
		var launch directLocalLaunch
		if err := json.Unmarshal(opts.StartupInput, &launch); err != nil {
			t.Fatal(err)
		}
		if launch.Engine.Model != "my-saved-model" || launch.Engine.Endpoint != session.OllamaHost() {
			t.Fatal("Direct local acquired a different server or model")
		}
	})
}

func TestDirectLocalLegacyPhoneNewOptions(t *testing.T) {
	h := newHarness(t)
	h.ui(func() {
		route := h.d.localModelList()[0]
		for _, in := range []writeBody{
			{Backend: "local", Model: route, Mode: "acceptEdits"},
			{Backend: "direct-local", Model: directLocalRoute(route), Mode: "default"},
		} {
			opts, fail := h.d.phoneNewSessionOptions(in)
			if fail != nil || opts.Model != directLocalRoute(route) || opts.Mode != "default" || opts.Codex {
				t.Fatalf("paired choice attempted a legacy process: %+v %v", opts, fail)
			}
		}
		if choice, _ := h.d.phoneNewSessionOptions(writeBody{Backend: "online", Model: "opus"}); choice.Model != "opus" || choice.Codex {
			t.Fatal("the explicit online Claude choice was altered")
		}
		if choice, _ := h.d.phoneNewSessionOptions(writeBody{Backend: "codex"}); !choice.Codex {
			t.Fatal("the explicit Codex choice was altered")
		}
	})
}

func TestDirectLocalColdLegacyTranscriptNeverUsesClaudeOnline(t *testing.T) {
	h := newDeskHarness(t, false)
	id := session.NewUUID()
	dir := filepath.Join(h.d.cfg.ProjectsRoot, transcript.Sanitize(h.proj))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, id+".jsonl")
	initial := `{"type":"user","message":{"role":"user","content":"old local context"}}` + "\n" +
		`{"type":"assistant","requestedModel":"former-model","message":{"id":"a","role":"assistant","model":"former-model","content":[{"type":"text","text":"local answer"}]}}` + "\n" +
		`{"type":"assistant","message":{"id":"b","role":"assistant","model":"claude-sonnet","content":[{"type":"text","text":"normal model marker"}]}}` + "\n"
	if err := os.WriteFile(log, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	infos, err := transcript.NewScanner(h.d.cfg.ProjectsRoot).Scan()
	if err != nil || len(infos) != 1 || infos[0].LegacyLocalModel != "former-model" {
		t.Fatalf("legacy usage was lost on cold scan: %+v %v", infos, err)
	}
	h.ui(func() {
		h.d.infos[id] = infos[0]
		s := h.d.session(id)
		if s == nil || !s.persisted || s.model != session.LegacyLocalUnknownPrefix+"former-model" {
			t.Fatalf("the historical route was replaced: %+v", s)
		}
		sourceCwd := s.cwd
		h.d.restoreSessions(&restoreState{Meta: map[string]sessMeta{
			id: {Model: "default"},
		}})
		h.d.restoreSessions(&restoreState{Meta: map[string]sessMeta{
			id: {Codex: true, Model: directLocalRoute("ollama:replacement"), Cwd: t.TempDir()},
		}})
		if s.codex || s.model != session.LegacyLocalUnknownPrefix+"former-model" || s.cwd != sourceCwd {
			t.Fatalf("restore metadata changed the historical backend: %+v", s)
		}
		if err := h.d.ensureProcess(s); err == nil || !strings.Contains(err.Error(), "Migrate to Direct local") || s.running() {
			t.Fatalf("legacy history could start another provider: %v", err)
		}
	})
	raw, err := os.ReadFile(log)
	if err != nil || string(raw) != initial {
		t.Fatal("opening the transcript altered its bytes")
	}
}

func TestDirectLocalColdTopicRequiresMatchingRouteEvidence(t *testing.T) {
	h := newDeskHarness(t, false)
	h.ui(func() {
		const id = "historical-topic-tab"
		const topic = "historical-topic"
		h.d.org.Kmem[id] = topic
		h.d.org.TopicSessions = map[string]topicSessionSettings{
			topic: {Cwd: h.proj, Model: "local:configured-server/exact-model"},
		}
		for _, test := range []struct {
			cwd, reported, want string
		}{
			{h.proj, "exact-model", "local:configured-server/exact-model"},
			{h.proj, "different-model", session.LegacyLocalUnknownPrefix + "different-model"},
			{filepath.Dir(h.proj), "exact-model", session.LegacyLocalUnknownPrefix + "exact-model"},
			{h.proj, "local:original-server/exact-model", "local:original-server/exact-model"},
		} {
			got := h.d.legacyTranscriptRoute(id, transcript.Info{Cwd: test.cwd, LegacyLocalModel: test.reported})
			if got != test.want {
				t.Errorf("historical route for %q in %q = %q, want %q", test.reported, test.cwd, got, test.want)
			}
		}
	})
}

func TestDirectLocalKeepsRunningLegacyProcess(t *testing.T) {
	h := newDeskHarness(t, false)
	var s *deskSession
	h.ui(func() {
		s = h.d.createSession(h.proj, "opus", "default")
		h.d.sendTo(s, "start the fake process")
	})
	h.eventually("fixture process is running", func() bool { return s.running() && !s.conv.Busy })
	h.ui(func() {
		process := s.proc
		s.model = "ollama:legacy-model"
		if err := h.d.ensureProcess(s); err != nil || s.proc != process {
			t.Fatal("an attached legacy process was replaced")
		}
		h.d.setModel(s, "sonnet")
		if s.model != "ollama:legacy-model" || s.proc != process {
			t.Fatal("an online model selection changed the running legacy route")
		}
	})
}
