package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/katachinosekai/quill/internal/chat"
	"github.com/katachinosekai/quill/internal/protocol"
)

func TestAuthoredNumberedReplyWithRationaleDesktopAndPhone(t *testing.T) {
	const prompt1 = "Should the report editor support custom shortcuts, with the rule that reusing a shortcut swaps the two keys?"
	const prompt2 = "Should the preview have its own setting (a slider), separate from the export setting? This rests on one usability test."
	want1 := []string{"Yes, support custom shortcuts and swaps.", "No, keep using preset shortcuts only."}
	want2 := []string{"Yes, split it.", "No, keep the existing shared setting until there's more evidence."}
	formatted := "1. **" + prompt1 + " Answers: " + strings.Join(want1, " | ") + "**\n" +
		"2. **" + prompt2 + " Answers: " + strings.Join(want2, " | ") + "**"
	t.Setenv("QUILL_PHONE_DIR", filepath.Join(t.TempDir(), "phone"))
	h := newHarness(t)
	var link string
	h.ui(func() {
		h.d.app.Preferences().SetInt("phonePort", 0)
		h.d.app.Preferences().SetBool("phoneControl", true)
		if err := h.d.startPhoneServer(); err != nil {
			t.Fatal(err)
		}
		link = h.d.pairLink()
		h.d.open(editsID)
	})
	defer h.ui(h.d.stopPhone)
	h.eventually("history", func() bool { return h.d.sessions[editsID].loaded })
	s := h.d.sessions[editsID]
	h.ui(func() { h.d.sendTo(s, "hi") })
	h.eventually("idle", func() bool { return s.running() && !s.conv.Busy })
	var seq int
	h.ui(func() {
		appendReply := func(body string) *chat.Item {
			content, _ := json.Marshal([]map[string]string{{"type": "text", "text": body}})
			return s.conv.Apply(&protocol.Event{Type: "assistant", Message: &protocol.Message{Role: "assistant", Content: content}})[0]
		}
		question := appendReply(formatted)
		seq = question.Seq
		appendReply("The analysis is ready.")
		v := h.d.chat
		v.show(s)
		o, _ := v.renderChoiceReply(question)
		if o == nil {
			t.Fatal("numbered replies should show a card")
		}
		want := append(append(append([]string{}, want1...), want2...), "Send answers")
		if got := buttonLabels(o); !slices.Equal(got, want) {
			t.Fatalf("desktop choice labels: %q", got)
		}
		got := strings.ReplaceAll(richTexts(o), "\n", "")
		if strings.Contains(got, "Answers:") || !strings.Contains(got, "This rests on one usability test.") {
			t.Fatalf("desktop prompt: %q", got)
		}
	})
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	a := unlockedClient(h, &apiClient{t: t, base: "https://127.0.0.1:" + q.Get("p"), key: q.Get("k"),
		c: &http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}})
	base := "/phone/session/" + editsID
	code, m, _ := a.do("GET", base+"/items", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET items: %d %v", code, m)
	}
	var item map[string]any
	for _, obj := range m["items"].([]any) {
		v := obj.(map[string]any)
		if v["seq"] == float64(seq) {
			item = v
		}
	}
	wire, _ := json.Marshal(item["numberedQuestions"])
	var qs []numberedPhoneQuestion
	if err := json.Unmarshal(wire, &qs); err != nil {
		t.Fatal(err)
	}
	if item["numberedQuestionsOpen"] != true || item["choices"] != nil || len(qs) != 2 ||
		qs[0].ID != "1" || qs[0].Num != "1" || qs[0].Text != prompt1 || qs[0].Kind != qSingle || !slices.Equal(qs[0].Options, want1) ||
		qs[1].ID != "2" || qs[1].Num != "2" || qs[1].Text != prompt2 || qs[1].Kind != qSingle || !slices.Equal(qs[1].Options, want2) {
		t.Fatalf("paired numbered questions: %v %+v", item, qs)
	}
	epoch, rev := int(m["epoch"].(float64)), int64(m["rev"].(float64))
	answer := map[string]any{"seq": seq, "action": "answerQuestions", "planAnswers": map[string]any{"1": 0}}
	if code, m, _ := a.do("POST", base+"/answer", "numbered-answer-00001", answer); code != http.StatusBadRequest || m["error"].(map[string]any)["code"] != "bad_request" {
		t.Fatalf("accepted an incomplete answer: %d %v", code, m)
	}
	answer["planAnswers"] = map[string]any{"1": 0, "2": 1}
	if code, m, _ := a.do("POST", base+"/answer", "numbered-answer-00002", answer); code != http.StatusOK || m["item"].(map[string]any)["numberedQuestionsOpen"] != false {
		t.Fatalf("POST numbered answers: %d %v", code, m)
	}
	if code, m, _ := a.do("POST", base+"/answer", "numbered-answer-00003", answer); code != http.StatusConflict || m["error"].(map[string]any)["code"] != "stale" {
		t.Fatalf("accepted a repeat answer: %d %v", code, m)
	}
	h.ui(func() {
		if got := lastUser(s); got != "Question 1: "+choiceReply(0, want1[0])+"\nQuestion 2: "+choiceReply(1, want2[1]) {
			t.Fatalf("batched phone reply: %q", got)
		}
	})
	if code, m, _ := a.do("GET", fmt.Sprintf("%s/items?epoch=%d&since=%d", base, epoch, rev), "", nil); code != http.StatusOK {
		t.Fatalf("GET incremental items: %d %v", code, m)
	} else if items, _ := m["items"].([]any); !slices.ContainsFunc(items, func(obj any) bool {
		v := obj.(map[string]any)
		return v["seq"] == float64(seq) && v["numberedQuestionsOpen"] == false
	}) {
		t.Fatalf("incremental sync did not close the answered card: %v", m)
	}
}

func TestAuthoredYesNeverApprovesWaitingPlan(t *testing.T) {
	const authored = "1. Is the preview visible? Answers: Yes. | No."
	for _, tc := range []struct{ question, reply string }{
		{authored, choiceReply(0, "Yes.")},
		{authored + "\n2. Which report? Answers: Draft. | Final.", "Question 1: " + choiceReply(0, "Yes.")},
		{"1. Is the preview visible? Answers: Check again. | Tell me later. | I don't know. | It is hidden. | Yes.", choiceReply(4, "Yes.")},
	} {
		c := &chat.Conversation{}
		c.Items = append(c.Items, &chat.Item{Kind: chat.Assistant, Text: tc.question})
		s := &deskSession{conv: c, planWait: true}
		if pick, ok := choicePick(tc.reply); !ok || pick != "Yes" {
			t.Fatalf("choice matcher did not preserve the pick %q", tc.reply)
		}
		if approvesPlan(s, tc.reply) {
			t.Fatalf("authored pick incorrectly approved waiting plan: %q", tc.reply)
		}
		c.AddUser(tc.reply)
		if approvesPlan(s, tc.reply) {
			t.Fatalf("echoed authored pick incorrectly approved waiting plan: %q", tc.reply)
		}
	}
}
