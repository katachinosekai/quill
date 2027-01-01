package chat

import (
	"regexp"
	"slices"
	"strings"
)

const authoredAnswerMarker = " Answers:"
const optionalRecommendation = " (recommended)"

var authoredAnswerBoundary = regexp.MustCompile(`\?(?:\*\*|__)?(?:[ \t]+.*?)?` + authoredAnswerMarker)

type authoredAnswerParts struct {
	question string // without the list number or an enclosing emphasis span
	prompt   string // as written, without the answer declaration
	list     string
}

// ParseAuthoredAnswers reads a single question followed by its literal answer
// values, separated by pipes. The caller may pass the numbered line or only
// its question and answers. The recommendation is metadata about one answer.
func ParseAuthoredAnswers(line string) (question string, answers []string, recommended int, ok bool) {
	parts, answers, recommended := parseAuthoredAnswers(line)
	if answers == nil {
		return "", nil, -1, false
	}
	return parts.question, answers, recommended, true
}

// AuthoredAnswerPrompt returns the original question's Markdown and numbering
// when the answer declaration is valid, for rendering above the controls.
func AuthoredAnswerPrompt(line string) (string, bool) {
	parts, answers, _ := parseAuthoredAnswers(line)
	return parts.prompt, answers != nil
}

func parseAuthoredAnswers(line string) (authoredAnswerParts, []string, int) {
	parts := splitAuthoredAnswers(line)
	if !strings.HasPrefix(parts.list, " ") {
		return parts, nil, -1
	}
	answers := strings.Split(parts.list, "|")
	if len(answers) < 2 {
		return parts, nil, -1
	}
	recommended := -1
	for i, answer := range answers {
		answer = strings.TrimSpace(answer)
		if strings.HasSuffix(strings.ToLower(answer), optionalRecommendation) {
			if recommended >= 0 {
				return parts, nil, -1
			}
			answer = strings.TrimSpace(answer[:len(answer)-len(optionalRecommendation)])
			recommended = i
		}
		if answer == "" || strings.EqualFold(answer, strings.TrimSpace(optionalRecommendation)) || slices.Contains(answers[:i], answer) {
			return parts, nil, -1
		}
		answers[i] = answer
	}
	return parts, answers, recommended
}

// HasAuthoredAnswerMarker reserves the answer syntax for preferences, even
// when its option list is incomplete. It must never become plan approval.
func HasAuthoredAnswerMarker(line string) bool {
	return splitAuthoredAnswers(line).question != ""
}

func splitAuthoredAnswers(line string) authoredAnswerParts {
	line = strings.TrimSpace(line)
	if strings.ContainsAny(line, "\r\n") {
		return authoredAnswerParts{}
	}
	// Keep byte offsets for slicing the original line, but ignore question
	// marks and answer declarations inside quotes, code, and parentheses.
	unquoted := quotedSpans.ReplaceAllStringFunc(line, func(span string) string {
		return strings.Repeat(" ", len(span))
	})
	for _, boundary := range authoredAnswerBoundary.FindAllStringIndex(unquoted, -1) {
		questionEnd, promptEnd := boundary[0]+1, boundary[1]-len(authoredAnswerMarker)
		prompt, list := line[:promptEnd], line[boundary[1]:]
		closing := strongMarker(line[questionEnd:promptEnd])
		question := line[:questionEnd] + line[questionEnd+len(closing):promptEnd]
		opening := strongMarker(question)
		question = numberedQ.ReplaceAllString(strings.TrimPrefix(question, opening), "")
		if opening == "" {
			opening = strongMarker(question)
			question = strings.TrimPrefix(question, opening)
		}
		if closing != "" && closing != opening {
			continue
		}
		if closing == "" && opening != "" {
			switch {
			case strings.HasSuffix(question, opening):
				question = strings.TrimSuffix(question, opening)
			case strings.HasSuffix(list, opening):
				list = strings.TrimSuffix(list, opening)
				prompt += opening
			default:
				question = numberedQ.ReplaceAllString(prompt, "")
			}
		}
		question = strings.TrimSpace(question)
		if question == "" || strings.HasPrefix(question, "?") || strings.HasPrefix(question, ">") || strings.HasPrefix(question, "|") || strings.HasPrefix(question, "`") || strings.HasPrefix(question, "\"") || strings.HasPrefix(question, "“") {
			return authoredAnswerParts{}
		}
		return authoredAnswerParts{question: question, prompt: prompt, list: list}
	}
	return authoredAnswerParts{}
}

func strongMarker(text string) string {
	if strings.HasPrefix(text, "**") || strings.HasPrefix(text, "__") {
		return text[:2]
	}
	return ""
}
