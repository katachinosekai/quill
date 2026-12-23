package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)

type Block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

type Message struct {
	StopReason string          `json:"stop_reason,omitempty"`
	ID         string          `json:"id,omitempty"`
	Role       string          `json:"role"`
	Model      string          `json:"model,omitempty"`
	Content    json.RawMessage `json:"content"`
	Usage      *Usage          `json:"usage,omitempty"`
}

type Usage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheCreation            struct {
		Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (u Usage) Context() int {
	return u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
}

func (m Message) Blocks() []Block {
	return ParseContent(m.Content)
}

func ParseContent(raw json.RawMessage) []Block {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if raw[0] == '"' {
		if json.Unmarshal(raw, &s) == nil {
			return []Block{{Type: "text", Text: s}}
		}
		return nil
	}
	var bs []Block
	if json.Unmarshal(raw, &bs) != nil {
		return nil
	}
	return bs
}

func ContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var parts []string
	for _, b := range ParseContent(raw) {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		case "tool_reference":
			parts = append(parts, "[tool reference]")
		}
	}
	return strings.Join(parts, "\n")
}

type StreamDelta struct {
	StopReason  string `json:"stop_reason,omitempty"`
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	PartialJSON string `json:"partial_json,omitempty"`
	Thinking    string `json:"thinking,omitempty"`
}

type StreamEvent struct {
	Type         string       `json:"type"`
	Index        int          `json:"index"`
	ContentBlock *Block       `json:"content_block,omitempty"`
	Delta        *StreamDelta `json:"delta,omitempty"`
	Message      *Message     `json:"message,omitempty"`
}

type ModelUsage struct {
	ContextWindow int     `json:"contextWindow"`
	CostUSD       float64 `json:"costUSD"`
}

type ControlRequest struct {
	Subtype               string            `json:"subtype"`
	ToolName              string            `json:"tool_name,omitempty"`
	DisplayName           string            `json:"display_name,omitempty"`
	Input                 json.RawMessage   `json:"input,omitempty"`
	Description           string            `json:"description,omitempty"`
	DecisionReason        string            `json:"decision_reason,omitempty"`
	BlockedPath           string            `json:"blocked_path,omitempty"`
	ToolUseID             string            `json:"tool_use_id,omitempty"`
	AgentID               string            `json:"agent_id,omitempty"` // set when a subagent made the call
	PermissionSuggestions []json.RawMessage `json:"permission_suggestions,omitempty"`
}

type ControlResponseBody struct {
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response,omitempty"`
	Error     string          `json:"error,omitempty"`
}

// ResultContinuing marks a Codex result followed by another input already accepted by the bridge.
const ResultContinuing = "quill_continuing"

const (
	CodexParentTurnStarted = "codex_parent_turn_started"
	CodexAgentWaitStarted  = "codex_agent_wait_started"
	CodexAgentWaitEnded    = "codex_agent_wait_ended"
	CodexWorkersStarted    = "codex_workers_started"
	CodexWorkersEnded      = "codex_workers_ended"
)

type Event struct {
	Type            string                `json:"type"`
	Subtype         string                `json:"subtype,omitempty"`
	SessionID       string                `json:"session_id,omitempty"`
	UUID            string                `json:"uuid,omitempty"`
	ParentUUID      string                `json:"parentUuid,omitempty"`
	ParentToolUseID *string               `json:"parent_tool_use_id,omitempty"`
	MessageRaw      json.RawMessage       `json:"message,omitempty"`
	Message         *Message              `json:"-"`
	MessageText     string                `json:"-"`
	Event           *StreamEvent          `json:"event,omitempty"`
	APIMessageID    string                `json:"api_message_id,omitempty"`
	ToolUseResult   json.RawMessage       `json:"tool_use_result,omitempty"`
	RequestID       string                `json:"request_id,omitempty"`
	Request         *ControlRequest       `json:"request,omitempty"`
	Response        *ControlResponseBody  `json:"response,omitempty"`
	Cwd             string                `json:"cwd,omitempty"`
	Model           string                `json:"model,omitempty"`
	PermissionMode  string                `json:"permissionMode,omitempty"`
	Status          string                `json:"status,omitempty"`
	State           string                `json:"state,omitempty"`
	IsError         bool                  `json:"is_error,omitempty"`
	Result          string                `json:"result,omitempty"`
	Suggestion      string                `json:"suggestion,omitempty"`
	RateLimit       *RateLimit            `json:"rate_limit_info,omitempty"`
	TerminalReason  string                `json:"terminal_reason,omitempty"`
	TotalCostUSD    float64               `json:"total_cost_usd,omitempty"`
	CodexTurn       *CodexTurnSettings    `json:"codex_turn,omitempty"`
	CodexUsage      *CodexUsage           `json:"codex_usage,omitempty"`
	NumTurns        int                   `json:"num_turns,omitempty"`
	DurationMS      int                   `json:"duration_ms,omitempty"`
	Usage           *Usage                `json:"usage,omitempty"`
	ModelUsage      map[string]ModelUsage `json:"modelUsage,omitempty"`
	Errors          []string              `json:"errors,omitempty"`
	ToolName        string                `json:"tool_name,omitempty"`
	ToolUseID       string                `json:"tool_use_id,omitempty"`
	TaskID          string                `json:"task_id,omitempty"`  // system task_* events
	AgentID         string                `json:"agent_id,omitempty"` // a subagent's events
	EstimatedTokens int                   `json:"estimated_tokens,omitempty"`
	IsSidechain     bool                  `json:"isSidechain,omitempty"`
	IsMeta          bool                  `json:"isMeta,omitempty"`
	Timestamp       string                `json:"timestamp,omitempty"`
	ToolUseResultT  json.RawMessage       `json:"toolUseResult,omitempty"`
	AiTitle         string                `json:"aiTitle,omitempty"`
	CustomTitle     string                `json:"customTitle,omitempty"`
	Summary         string                `json:"summary,omitempty"`
	Raw             json.RawMessage       `json:"-"`
}

func ParseLine(line []byte) (*Event, error) {
	var ev Event
	if err := json.Unmarshal(line, &ev); err != nil {
		return nil, err
	}
	if ev.Type == "" {
		return nil, fmt.Errorf("protocol: line without type")
	}
	ev.Raw = append(json.RawMessage(nil), line...)
	if len(ev.MessageRaw) > 0 {
		switch ev.MessageRaw[0] {
		case '{':
			var m Message
			if json.Unmarshal(ev.MessageRaw, &m) == nil {
				ev.Message = &m
			}
		case '"':
			json.Unmarshal(ev.MessageRaw, &ev.MessageText)
		}
	}
	return &ev, nil
}

func (e *Event) IsSubagent() bool {
	return e.ParentToolUseID != nil && *e.ParentToolUseID != ""
}

// IsProviderRefusal uses structured turn metadata, never displayed text.
func (e *Event) IsProviderRefusal() bool {
	if e.IsSubagent() || e.IsSidechain {
		return false
	}
	switch e.Type {
	case "system":
		return e.Subtype == "model_refusal_no_fallback"
	case "assistant":
		return e.Message != nil && e.Message.StopReason == "refusal"
	case "stream_event":
		return e.Event != nil && e.Event.Type == "message_delta" &&
			e.Event.Delta != nil && e.Event.Delta.StopReason == "refusal"
	case "result":
		return e.TerminalReason == "refusal"
	}
	return false
}

func (e *Event) LastContext(model ...string) (used, window int) {
	if e.Usage != nil {
		var it struct {
			Usage struct {
				Iterations []Usage `json:"iterations"`
			} `json:"usage"`
		}
		if json.Unmarshal(e.Raw, &it) == nil && len(it.Usage.Iterations) > 0 {
			used = it.Usage.Iterations[len(it.Usage.Iterations)-1].Context()
		}
	}
	for _, mu := range e.ModelUsage {
		if mu.ContextWindow > window {
			window = mu.ContextWindow
		}
	}
	for _, m := range model {
		m = strings.TrimPrefix(m, "ollama:")
		if m == "" {
			continue
		}
		if mu, ok := e.ModelUsage[m]; ok && mu.ContextWindow > 0 {
			return used, mu.ContextWindow
		}
	}
	return used, window
}

func line(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}

const CodexSteerNow = "quill_codex_steer_now"

func UserMessage(text string) []byte {
	return userMessage(text, "")
}

func SteerMessage(text string) []byte {
	return userMessage(text, CodexSteerNow)
}

type CodexTurnSettings struct {
	Model, Mode, Effort, ModeInstructions string
}

func CodexUserMessage(text string, steer bool, settings CodexTurnSettings) []byte {
	subtype := ""
	if steer {
		subtype = CodexSteerNow
	}
	return userMessageWithSettings(text, subtype, &settings)
}

func userMessage(text, subtype string) []byte {
	return userMessageWithSettings(text, subtype, nil)
}

func userMessageWithSettings(text, subtype string, settings *CodexTurnSettings) []byte {
	message := map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": text},
		"parent_tool_use_id": nil,
		"session_id":         "",
	}
	if subtype != "" {
		message["subtype"] = subtype
	}
	if settings != nil {
		message["codex_turn"] = settings
	}
	return line(message)
}

func ControlRequestLine(id string, req map[string]any) []byte {
	return line(map[string]any{"type": "control_request", "request_id": id, "request": req})
}

func Initialize(id string) []byte {
	return ControlRequestLine(id, map[string]any{"subtype": "initialize"})
}

// Interrupt is a person's Stop: it ends the current turn only. Without
// spare_background_tasks the CLI also kills the session's running background
// agents and workflows (it "fails closed" unless the client declared
// perTaskStopAffordance at initialize, which needs a per-task stop_task
// control Quill Desktop does not have). Checked against Claude Code 2.1.323;
// a CLI that does not read the field treats it as a plain interrupt.
func Interrupt(id string) []byte {
	return ControlRequestLine(id, map[string]any{"subtype": "interrupt", "spare_background_tasks": true})
}

// InterruptAll ends the turn and the session's background agents too.
func InterruptAll(id string) []byte {
	return ControlRequestLine(id, map[string]any{"subtype": "interrupt"})
}

func SetPermissionMode(id, mode string) []byte {
	return ControlRequestLine(id, map[string]any{"subtype": "set_permission_mode", "mode": mode})
}

func SetModel(id, model string) []byte {
	var m any = model
	if model == "" || model == "default" {
		m = nil
	}
	return ControlRequestLine(id, map[string]any{"subtype": "set_model", "model": m})
}

func RemoteControl(id string, enabled bool) []byte {
	return ControlRequestLine(id, map[string]any{"subtype": "remote_control", "enabled": enabled})
}

func RenameSession(id, title string) []byte {
	return ControlRequestLine(id, map[string]any{"subtype": "rename_session", "title": title, "source": "host"})
}

type Decision int

const (
	Allow Decision = iota
	AllowAlways
	Deny
)

func PermissionResponse(requestID string, d Decision, req *ControlRequest, denyMessage string) []byte {
	var body map[string]any
	switch d {
	case Allow, AllowAlways:
		input := json.RawMessage(`{}`)
		if req != nil && len(req.Input) > 0 {
			input = req.Input
		}
		body = map[string]any{"behavior": "allow", "updatedInput": input}
		if d == AllowAlways && req != nil {
			body["updatedPermissions"] = alwaysRules(req)
		}
	default:
		if denyMessage == "" {
			denyMessage = "The user denied this tool use."
		}
		body = map[string]any{"behavior": "deny", "message": denyMessage}
	}
	return ControlResponseLine(requestID, body)
}

type Question struct {
	Question    string `json:"question"`
	Header      string `json:"header"`
	MultiSelect bool   `json:"multiSelect"`
	Options     []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
}

func ParseQuestions(input json.RawMessage) []Question {
	var in struct {
		Questions []Question `json:"questions"`
	}
	_ = json.Unmarshal(input, &in)
	return in.Questions
}

func AnswerQuestions(requestID string, req *ControlRequest, answers map[string]string) []byte {
	input := map[string]any{}
	if req != nil {
		_ = json.Unmarshal(req.Input, &input)
	}
	input["answers"] = answers
	return ControlResponseLine(requestID, map[string]any{"behavior": "allow", "updatedInput": input})
}

func alwaysRules(req *ControlRequest) []any {
	var out []any
	for _, s := range req.PermissionSuggestions {
		var m map[string]any
		if json.Unmarshal(s, &m) == nil {
			m["destination"] = "session"
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		out = append(out, map[string]any{
			"type":        "addRules",
			"rules":       []any{map[string]any{"toolName": req.ToolName}},
			"behavior":    "allow",
			"destination": "session",
		})
	}
	return out
}

type Rule struct {
	Tool    string
	Content string
}

func ParseRule(s string) (Rule, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Rule{}, false
	}
	i := strings.IndexByte(s, '(')
	if i < 0 {
		return Rule{Tool: s}, !strings.ContainsAny(s, " )")
	}
	if !strings.HasSuffix(s, ")") || i == 0 || strings.ContainsAny(s[:i], " )") {
		return Rule{}, false
	}
	r := Rule{Tool: s[:i], Content: strings.TrimSpace(s[i+1 : len(s)-1])}
	return r, r.Content != ""
}

func (r Rule) String() string {
	if r.Content == "" {
		return r.Tool
	}
	return r.Tool + "(" + r.Content + ")"
}

func AllowWithRules(requestID string, req *ControlRequest, rules []Rule, destination string) []byte {
	input := json.RawMessage(`{}`)
	if req != nil && len(req.Input) > 0 {
		input = req.Input
	}
	var values []any
	for _, r := range rules {
		v := map[string]any{"toolName": r.Tool}
		if r.Content != "" {
			v["ruleContent"] = r.Content
		}
		values = append(values, v)
	}
	return ControlResponseLine(requestID, map[string]any{
		"behavior":     "allow",
		"updatedInput": input,
		"updatedPermissions": []any{map[string]any{
			"type":        "addRules",
			"rules":       values,
			"behavior":    "allow",
			"destination": destination,
		}},
	})
}

func ControlResponseLine(requestID string, body any) []byte {
	return line(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response":   body,
		},
	})
}

func ControlErrorLine(requestID, msg string) []byte {
	return line(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "error",
			"request_id": requestID,
			"error":      msg,
		},
	})
}

type RemoteControlInfo struct {
	SessionURL string `json:"session_url"`
	ConnectURL string `json:"connect_url"`
}

func (e *Event) RemoteControlInfo() (RemoteControlInfo, bool) {
	var info RemoteControlInfo
	if e.Response == nil || len(e.Response.Response) == 0 {
		return info, false
	}
	if json.Unmarshal(e.Response.Response, &info) != nil || info.SessionURL == "" {
		return info, false
	}
	return info, true
}

type Command struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	ArgumentHint string `json:"argumentHint"`
}

func ParseCommands(raw json.RawMessage) []Command {
	var body struct {
		Commands []Command `json:"commands"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	out := body.Commands[:0]
	for _, c := range body.Commands {
		if c.Name != "" {
			out = append(out, c)
		}
	}
	return out
}

// Agent is one subagent Claude Code offers (initialize reply "agents").
type Agent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Model       string `json:"model"`
}

func ParseAgents(raw json.RawMessage) []Agent {
	var body struct {
		Agents []Agent `json:"agents"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	var out []Agent
	for _, a := range body.Agents {
		if a.Name != "" {
			out = append(out, a)
		}
	}
	return out
}

type RateWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    int64   `json:"resetsAt"`
	Status      string  `json:"status"`
}

type RateLimit struct {
	Status         string                `json:"status"`
	Type           string                `json:"rateLimitType"`
	Utilization    float64               `json:"utilization"`
	ResetsAt       int64                 `json:"resetsAt"`
	UnifiedWindows map[string]RateWindow `json:"unifiedWindows"`
	OverageStatus  string                `json:"overageStatus,omitempty"`
	OverageReason  string                `json:"overageDisabledReason,omitempty"`
	UsingOverage   bool                  `json:"isUsingOverage,omitempty"`
}

func (r *RateLimit) Window(name string) (RateWindow, bool) {
	if r == nil {
		return RateWindow{}, false
	}
	if w, ok := r.UnifiedWindows[name]; ok {
		return w, true
	}
	if r.Type == name {
		return RateWindow{Utilization: r.Utilization, ResetsAt: r.ResetsAt, Status: r.Status}, true
	}
	return RateWindow{}, false
}
