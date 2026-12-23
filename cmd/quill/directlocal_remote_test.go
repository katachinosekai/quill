package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPairedDirectLocalSession(t *testing.T) {
	t.Setenv("QUILL_PHONE_DIR", filepath.Join(t.TempDir(), "phone"))
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model    string
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Model != "paired-fixture" || len(in.Messages) == 0 {
			t.Errorf("unexpected model request %s: %+v, %v", r.URL.Path, in, err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch content := string(in.Messages[len(in.Messages)-1].Content); {
		case strings.Contains(content, "Write the paired fixture"):
			fmt.Fprint(w, `{"role":"assistant","id":"first","stop_reason":"tool_use","content":[{"type":"tool_use","id":"paired-tool","name":"Write","input":{"file_path":"paired-fixture.txt","content":"approved fixture"}}]}`)
		case strings.Contains(content, "paired-tool"):
			fmt.Fprint(w, `{"role":"assistant","id":"second","stop_reason":"end_turn","content":[{"type":"text","text":"Finished paired fixture"}]}`)
		default:
			t.Errorf("unexpected turn: %s", content)
			http.Error(w, "unexpected turn", http.StatusBadRequest)
		}
	}))
	defer provider.Close()
	t.Setenv("QUILL_OLLAMA_URL", provider.URL)
	h := newHarness(t)
	var link string
	var direct, focused *deskSession
	h.ui(func() {
		d := h.d
		d.cfg.DirectLocalRoot = t.TempDir()
		d.kmemOff = true
		direct = d.createSession(h.proj, directLocalRoute("ollama:paired-fixture"), "default")
		focused = d.createSession(h.proj, direct.model, "default")
		if err := d.startPhoneServer(); err != nil {
			t.Fatal(err)
		}
		link = d.pairLink()
	})
	defer h.ui(h.d.stopPhone)
	conf, err := parsePairLink(link)
	if err != nil {
		t.Fatal(err)
	}
	a := &apiClient{t: t, base: fmt.Sprintf("https://127.0.0.1:%d", conf.Port), key: conf.Key, c: newRemoteClient(conf.FP)}
	if code, m, _ := a.do("GET", "/phone/sessions", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("paired but locked device: %d %v", code, m)
	}
	unlockedClient(h, a)
	code, list, _ := a.do("GET", "/phone/sessions", "", nil)
	found := false
	for _, item := range list["sessions"].([]any) {
		s := item.(map[string]any)
		found = found || s["id"] == direct.id && s["backend"] == "direct-local"
	}
	if code != http.StatusOK || list["control"] != false || !found {
		t.Fatalf("read-only session list: %d %v", code, list)
	}
	base := "/phone/session/" + url.PathEscape(direct.id)
	post := func(path, key string, body any, status int, errorCode string) map[string]any {
		t.Helper()
		time.Sleep(110 * time.Millisecond)
		code, m, _ := a.do("POST", base+path, key, body)
		if code != status || errCode(m) != errorCode {
			t.Fatalf("%s: %d %v", path, code, m)
		}
		return m
	}
	prompt := map[string]string{"text": "Write the paired fixture"}
	post("/send", "direct-fixture-global-off", prompt, http.StatusForbidden, "control_off")
	var device string
	h.ui(func() {
		device = h.d.phones()[0].ID
		h.d.app.Preferences().SetBool("phoneControl", true)
		h.d.setDeviceControl(device, false)
	})
	post("/send", "direct-fixture-device-off", prompt, http.StatusForbidden, "control_off")
	h.ui(func() { h.d.setDeviceControl(device, true) })
	if m := post("/send", "direct-fixture-granted", prompt, http.StatusOK, ""); m["queued"] != false {
		t.Fatalf("send did not start the turn: %v", m)
	}
	var requestID string
	h.eventually("Direct local native tool approval", func() bool {
		for _, it := range direct.conv.PendingPermissions() {
			requestID = it.RequestID
		}
		return requestID != ""
	})
	h.ui(func() { h.d.setDeviceControl(device, false) })
	if code, m, _ := a.do("GET", base+"/items", "", nil); code != http.StatusOK || !strings.Contains(fmt.Sprint(m["items"]), requestID) {
		t.Fatalf("read-only device can still see pending approval: %d %v", code, m)
	}
	answer := map[string]string{"requestId": requestID, "action": "allow"}
	post("/answer", "direct-fixture-grant-revoked", answer, http.StatusForbidden, "control_off")
	target := filepath.Join(h.proj, "paired-fixture.txt")
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("file appeared without a granted approval: %v", err)
	}
	h.ui(func() { h.d.setDeviceControl(device, true) })
	wrong := "/phone/session/" + url.PathEscape(focused.id) + "/answer"
	time.Sleep(110 * time.Millisecond)
	if code, m, _ := a.do("POST", wrong, "direct-fixture-wrong-session", answer); code != http.StatusNotFound {
		t.Fatalf("approval was routable through another tab: %d %v", code, m)
	}
	post("/answer", "direct-fixture-exact-session", answer, http.StatusOK, "")
	h.eventually("Direct local tool finishes", func() bool {
		for _, it := range direct.conv.Items {
			if it.Text == "Finished paired fixture" {
				return true
			}
		}
		return false
	})
	if data, err := os.ReadFile(target); err != nil || string(data) != "approved fixture" {
		t.Fatalf("fixture file after approval: %q, %v", data, err)
	}
	h.ui(func() {
		if h.d.current != focused || len(focused.conv.Items) != 0 {
			t.Fatal("the paired turn changed the focused tab")
		}
		h.d.revokePhone(device)
	})
	if code, m, _ := a.do("GET", base+"/items", "", nil); code != http.StatusForbidden {
		t.Fatalf("revoked device can still read: %d %v", code, m)
	}
}
