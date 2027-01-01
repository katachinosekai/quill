package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type numberedPhoneQuestion struct {
	ID          string    `json:"id"`
	Num         string    `json:"num"`
	Text        string    `json:"text"`
	Kind        planQKind `json:"kind"`
	Options     []string  `json:"options"`
	Recommended int       `json:"recommended"`
}

func numberedQuestionsJSON(qs []numChoiceQ) []numberedPhoneQuestion {
	out := make([]numberedPhoneQuestion, 0, len(qs))
	for _, q := range qs {
		// Position is the answer ID; displayed numbers can repeat or skip.
		question := numberedPhoneQuestion{
			ID: strconv.Itoa(q.idx + 1), Num: q.num, Text: strings.TrimPrefix(q.title, q.num+". "),
			Kind: qText, Options: []string{}, Recommended: -1,
		}
		if len(q.opts) > 0 {
			question.Kind, question.Options, question.Recommended = qSingle, q.opts, q.rec
		}
		out = append(out, question)
	}
	return out
}

func parseNumberedQuestionAnswers(qs []numChoiceQ, raw map[string]json.RawMessage) (string, error) {
	picks, texts := map[int]int{}, map[int]string{}
	matched := 0
	for _, q := range qs {
		id := strconv.Itoa(q.idx + 1)
		value, provided := raw[id]
		if provided {
			matched++
			if string(value) == "null" {
				return "", fmt.Errorf("question %s: leave an optional answer out instead of using null", q.num)
			}
		}
		if len(q.opts) == 0 {
			if provided {
				var answer string
				if json.Unmarshal(value, &answer) != nil {
					return "", fmt.Errorf("question %s needs a text answer", q.num)
				}
				texts[q.idx] = answer
			}
			continue
		}
		var index int
		if !provided || json.Unmarshal(value, &index) != nil || index < 0 || index >= len(q.opts) {
			return "", fmt.Errorf("question %s needs an option index from 0 to %d", q.num, len(q.opts)-1)
		}
		picks[q.idx] = index
	}
	if matched != len(raw) {
		return "", fmt.Errorf("answers include an unknown question ID")
	}
	return multiChoiceReply(qs, picks, texts), nil
}
