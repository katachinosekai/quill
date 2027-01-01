package chat

import (
	"slices"
	"strings"
	"testing"
)

func TestParseAuthoredAnswers(t *testing.T) {
	const line = "**1. Which room? Answers: i'll use A, or B. (recommended) | C: the quiet room. | Keep `(y/n)`! | I don't know? | I'll type my answer.**"
	question, answers, rec, ok := ParseAuthoredAnswers(line)
	want := []string{"i'll use A, or B.", "C: the quiet room.", "Keep `(y/n)`!", "I don't know?", "I'll type my answer."}
	if !ok || question != "Which room?" || rec != 0 || !slices.Equal(answers, want) {
		t.Fatalf("got %q, %q, %d, %t", question, answers, rec, ok)
	}
	for _, line := range []string{
		"1. Pick one? Answers: A. | | B.",
		"1. Pick one? Answers: A. | A.",
		"1. Pick one? Answers: A. (recommended) | B. (recommended)",
		"1. Pick one? Answers: A or B?",
		"> 1. Pick one? Answers: A. | B.",
		"`1. Pick one? Answers: A. | B.`",
	} {
		if _, _, _, ok := ParseAuthoredAnswers(line); ok {
			t.Errorf("parsed %q", line)
		}
	}
}

func TestParseAuthoredAnswersAfterFormattedQuestion(t *testing.T) {
	const question = "What should I do with the 30 `preview-*` folders in /tmp?"
	want := []string{"Delete them all.", "Keep them, they're still needed.", "Check with the report team first and delete only finished leftovers."}
	const list = " Answers: Delete them all. | Keep them, they're still needed. (recommended) | Check with the report team first and delete only finished leftovers."
	for _, line := range []string{"2. **" + question + "**" + list, "2. __" + question + "__" + list, "**2. " + question + "**" + list} {
		got, answers, rec, ok := ParseAuthoredAnswers(line)
		if !ok || got != question || rec != 1 || !slices.Equal(answers, want) {
			t.Errorf("%q parsed as %q, %q, %d, %t", line, got, answers, rec, ok)
		}
		if prompt, ok := AuthoredAnswerPrompt(line); !ok || prompt != strings.TrimSuffix(line, list) {
			t.Errorf("rendered prompt: %q, %t", prompt, ok)
		}
	}
	const incomplete = "2. **Can I run steps 1–2?** Answers: Yes (recommended) or no?"
	if !HasAuthoredAnswerMarker(incomplete) || TextAsksApproval(incomplete) {
		t.Errorf("incomplete authored answers must remain distinct from approval: %s", incomplete)
	}
	for _, line := range []string{
		"> 2. **Pick one?** Answers: A. | B.",
		"2. **`Pick one?** Answers: A. | B.`",
		"2. **\"Pick one?** Answers: A. | B.\"",
		"```\n2. **Pick one?** Answers: A. | B.\n```",
	} {
		if HasAuthoredAnswerMarker(line) {
			t.Errorf("found answer declaration in example %q", line)
		}
	}
	const literal = "2. **Pick one?** Answers: A. | **B.**"
	if _, options, _, ok := ParseAuthoredAnswers(literal); !ok || options[1] != "**B.**" {
		t.Errorf("answer formatting lost: %q", options)
	}
}

func TestParseAuthoredAnswersAfterRationale(t *testing.T) {
	const question = "Should the preview have its own setting (a slider), separate from the export setting?"
	const rationale = " This rests on one usability test."
	const list = " Answers: Yes, split it. | No, keep the existing shared setting until there's more evidence."
	want := []string{"Yes, split it.", "No, keep the existing shared setting until there's more evidence."}
	for _, tc := range []struct{ line, prompt string }{
		{"2. " + question + rationale + list, "2. " + question + rationale},
		{"2. **" + question + "**" + rationale + list, "2. **" + question + "**" + rationale},
		{"**2. " + question + rationale + "**" + list, "**2. " + question + rationale + "**"},
		{"2. **" + question + rationale + list + "**", "2. **" + question + rationale + "**"},
	} {
		got, answers, rec, ok := ParseAuthoredAnswers(tc.line)
		if !ok || got != question+rationale || rec != -1 || !slices.Equal(answers, want) {
			t.Errorf("%q parsed as %q, %q, %d, %t", tc.line, got, answers, rec, ok)
		}
		if prompt, ok := AuthoredAnswerPrompt(tc.line); !ok || prompt != tc.prompt {
			t.Errorf("%q rendered as %q, %t", tc.line, prompt, ok)
		}
	}
	for _, line := range []string{
		`2. The text "Pick one?" introduces these. Answers: A. | B.`,
		`2. Pick one? The example reads "Answers: A. | B."`,
	} {
		if HasAuthoredAnswerMarker(line) {
			t.Errorf("found answer declaration in example %q", line)
		}
	}
	const incomplete = "2. Can I run steps 1–2? This is a preference. Answers: Yes (recommended) or no?"
	if !HasAuthoredAnswerMarker(incomplete) || TextAsksApproval(incomplete) {
		t.Errorf("incomplete authored answers must remain distinct from approval: %s", incomplete)
	}
}
