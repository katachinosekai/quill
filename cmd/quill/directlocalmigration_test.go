package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLegacyLocalMigrationKeepsHistoryAndOnlyPreparesDraft(t *testing.T) {
	const draft = "Historical checkpoint for fixture-topic:\n\nReviewed checkpoint only"
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerCalls.Add(1)
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected Direct request: %s", r.URL.Path)
		}
		var in struct {
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Messages) != 1 ||
			!strings.Contains(string(in.Messages[0].Content), "Reviewed checkpoint only") {
			t.Errorf("Direct turn contained more than the reviewed checkpoint: %+v, %v", in, err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"role":"assistant","id":"after","stop_reason":"end_turn","content":[{"type":"text","text":"Fresh Direct reply"}]}`)
	}))
	defer provider.Close()
	t.Setenv("QUILL_OLLAMA_URL", provider.URL)
	h := newHarness(t)
	var old *deskSession
	var calls atomic.Int32
	h.ui(func() {
		d := h.d
		d.cfg.DirectLocalRoot = t.TempDir()
		old = d.createSession(h.proj, "default", "plan")
		old.model = "ollama:fixture-model"
		d.org.Kmem[old.id] = "fixture-topic"
		d.input.SetText("original unsent draft")
		old.conv.AddUser("original transcript message")
		old.queue = []string{"old queued work"}
		old.restartPending = true
		d.kmemRun = migrationFixtureKmem(t, old.id, &calls, "")
		d.kmemVer.reset()
		m, err := d.legacyLocalMigrationTarget(old)
		if err != nil {
			t.Fatal(err)
		}
		old.localMigration = m
		d.approveLegacyLocalMigration(old, m, "Reviewed checkpoint only")
		d.approveLegacyLocalMigration(old, m, "Duplicate submission")
		if !m.approved || m.reservation != nil || old.restartPending || len(old.queue) != 1 || d.current != old {
			t.Fatal("migration did not wait for the original queue")
		}
	})
	h.ui(func() {
		if calls.Load() != 0 {
			t.Fatal("kmem was checked before the original queue finished")
		}
		old.queue = nil // the original provider drained this queue
		h.d.pollLegacyLocalMigrations()
		h.d.pollLegacyLocalMigrations()
	})
	h.eventually("Direct tab published with the reviewed draft", func() bool {
		return h.d.current != old && h.d.current != nil && h.d.input.Text == draft
	})
	var next *deskSession
	h.ui(func() {
		d := h.d
		next = d.current
		if calls.Load() != 1 || providerCalls.Load() != 0 || next.running() || next.id == old.id || next.cwd != old.cwd ||
			next.model != "direct-local:ollama:fixture-model" || next.mode != "plan" || d.org.Kmem[next.id] != "fixture-topic" ||
			d.org.Kmem[old.id] != "" || d.org.TopicSessions["fixture-topic"].Model != next.model {
			t.Fatalf("migration did not publish one fresh destination: model %q, mode %q, calls %d/%d", next.model, next.mode, calls.Load(), providerCalls.Load())
		}
		if d.strip.draft(old.id) != "original unsent draft" || len(old.conv.Items) == 0 ||
			old.conv.Items[0].Text != "original transcript message" || countMessages(next.conv) != 0 {
			t.Fatal("migration failed to preserve the original context or copied it into Direct local")
		}
		log, _, _ := d.directLocalFiles(next.id)
		data, err := os.ReadFile(log)
		if err != nil || strings.Contains(string(data), "checkpoint") || !strings.Contains(string(data), provider.URL) {
			t.Fatalf("fresh provider record was wrong: %q, %v", data, err)
		}
		d.send(d.input.Text)
	})
	h.eventually("owner's explicit Direct turn", func() bool {
		for _, it := range next.conv.Items {
			if it.Text == "Fresh Direct reply" {
				return true
			}
		}
		return false
	})
	if providerCalls.Load() != 1 {
		t.Fatalf("explicit send invoked the provider %d times", providerCalls.Load())
	}
}

func TestLegacyLocalMigrationCLIOpensUnapprovedBlankReview(t *testing.T) {
	if !peerCredsSupported {
		t.Skip("requires authenticated Unix socket peers")
	}
	h := newHarness(t)
	sock := filepath.Join(t.TempDir(), "quill.sock")
	var old *deskSession
	var calls atomic.Int32
	h.ui(func() {
		d := h.d
		d.cfg.DirectLocalRoot = t.TempDir()
		old = d.createSession(h.proj, "default", "default")
		old.model = "ollama:fixture-model"
		d.org.Kmem[old.id] = "fixture-topic"
		d.kmemRun = migrationFixtureKmem(t, old.id, &calls, "")
		d.kmemVer.reset()
		d.listenInstance(sock)
	})
	run := func(args ...string) (int, string) {
		var out, errOut bytes.Buffer
		code := localMigrationCLI(sock, args, &out, &errOut)
		return code, out.String() + errOut.String()
	}
	if code, msg := run("fixture-topic"); code != 2 || !strings.Contains(msg, "usage") {
		t.Fatalf("name-based target returned %d, %q", code, msg)
	}
	if code, msg := run("id:" + old.id); code != 0 || msg != "Direct local migration review requested in Quill Desktop.\n" {
		t.Fatalf("exact UUID returned %d, %q", code, msg)
	}
	h.eventually("owner's Direct local migration review", func() bool {
		return h.w.Canvas().Overlays().Top() != nil
	})
	if code, msg := run("id:" + old.id); code != 0 || !strings.Contains(msg, "already open or pending") {
		t.Fatalf("duplicated review returned %d, %q", code, msg)
	}
	h.ui(func() {
		if m := old.localMigration; m == nil || m.approved || m.reservation != nil || m.checkpoint != "" ||
			calls.Load() != 0 || h.d.org.Kmem[old.id] != "fixture-topic" {
			t.Fatal("socket review submitted a migration or exposed prior state")
		}
		// Approve an empty review as if the owner cleared the field.
		h.d.approveLegacyLocalMigration(old, old.localMigration, "")
	})
	h.eventually("fresh blank Direct local draft", func() bool {
		next := h.d.current
		return next != nil && next != old && h.d.org.Kmem[next.id] == "fixture-topic" &&
			h.d.input.Text == "" && !next.running() && countMessages(next.conv) == 0
	})
}

func TestLegacyLocalMigrationRejectsOutstandingClaim(t *testing.T) {
	h := newHarness(t)
	var old *deskSession
	var calls atomic.Int32
	h.ui(func() {
		d := h.d
		d.cfg.DirectLocalRoot = t.TempDir()
		old = d.createSession(h.proj, "default", "default")
		old.model = "ollama:fixture-model"
		d.org.Kmem[old.id] = "fixture-topic"
		d.kmemRun = migrationFixtureKmem(t, old.id, &calls, `{"id":"t123abc","status":"claimed","owner":"fixture-topic"}`)
		d.kmemVer.reset()
		m, err := d.legacyLocalMigrationTarget(old)
		if err != nil {
			t.Fatal(err)
		}
		old.localMigration = m
		d.approveLegacyLocalMigration(old, m, "reviewed")
	})
	h.eventually("claim prevents migration", func() bool {
		return old.localMigration == nil && hasNotice(old, "Direct local migration stopped: release or transfer the original topic's task claim t123abc before migrating")
	})
	h.ui(func() {
		if h.d.current != old || h.d.org.Kmem[old.id] != "fixture-topic" || old.agentHandoff != nil ||
			h.d.org.TopicSessions["fixture-topic"].Model != "" {
			t.Fatal("the rejected migration changed the owner or target backend")
		}
	})
}

func TestLegacyLocalMigrationKeepsWorkReceivedDuringKmemCheck(t *testing.T) {
	h := newHarness(t)
	var old *deskSession
	var calls atomic.Int32
	checking := make(chan struct{}, 1)
	returnCheck := make(chan struct{})
	h.ui(func() {
		d := h.d
		d.cfg.DirectLocalRoot = t.TempDir()
		old = d.createSession(h.proj, "default", "default")
		old.model = "ollama:fixture-model"
		d.org.Kmem[old.id] = "fixture-topic"
		run := migrationFixtureKmem(t, old.id, &calls, "")
		d.kmemRun = func(prog string, args ...string) (string, error) {
			if len(args) > 2 && args[2] == "end-check" {
				checking <- struct{}{}
				<-returnCheck
			}
			return run(prog, args...)
		}
		d.kmemVer.reset()
		m, err := d.legacyLocalMigrationTarget(old)
		if err != nil {
			t.Fatal(err)
		}
		old.localMigration = m
		d.approveLegacyLocalMigration(old, m, "")
	})
	defer close(returnCheck)
	h.eventually("idle source reserved for kmem", func() bool { return len(checking) == 1 })
	h.ui(func() {
		h.d.sendTo(old, "new work for the original provider")
	})
	// Release the check without losing the deferred cleanup if an assertion
	// above exits the test.
	returnCheck <- struct{}{}
	h.eventually("new message aborts the migration", func() bool {
		return old.localMigration == nil && hasNotice(old, "the original session changed while kmem checked it")
	})
	h.ui(func() {
		if h.d.current != old || h.d.org.Kmem[old.id] != "fixture-topic" || old.agentHandoff != nil ||
			len(old.queue) != 1 || old.queue[0] != "new work for the original provider" {
			t.Fatal("verification consumed work or changed topic ownership")
		}
	})
}

func migrationFixtureKmem(t *testing.T, id string, calls *atomic.Int32, claim string) func(string, ...string) (string, error) {
	t.Helper()
	return func(prog string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "version --json":
			return `{"api":1,"kmem":"1.21.0","features":["end-check","sessions"]}`, nil
		case "--as fixture-topic end-check --session " + id + " --json":
			calls.Add(1)
			return fmt.Sprintf(`{"api":1,"ok":true,"name":"fixture-topic","session":"cs:%s","blockers":[]}`, id), nil
		case "task list --json":
			return fmt.Sprintf(`{"api":1,"tasks":[%s]}`, claim), nil
		case "sessions --live --json":
			return `{"api":1,"sessions":[]}`, nil
		default:
			return "", fmt.Errorf("fixture does not supply %s %v", prog, args)
		}
	}
}
