package localagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/katachinosekai/quill/internal/protocol"
)

const maxResponse = 8 << 20

type apiMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type provider struct {
	endpoint, key string
	client        *http.Client
}

func directProvider(base, key string) (provider, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Fragment != "" {
		return provider{}, errors.New("invalid Local Messages endpoint")
	}
	path := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(path, "/v1/messages"):
	case strings.HasSuffix(path, "/v1"):
		path += "/messages"
	default:
		path += "/v1/messages"
	}
	if path != u.Path {
		u.RawPath = ""
	}
	u.Path = path
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return provider{u.String(), key, &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

func (p provider) request(ctx context.Context, model, system string, messages []apiMessage, tools []Tool, stream func(json.RawMessage) error) (protocol.Message, error) {
	payload := struct {
		Model     string       `json:"model"`
		System    string       `json:"system"`
		Messages  []apiMessage `json:"messages"`
		Tools     []Tool       `json:"tools,omitempty"`
		MaxTokens int          `json:"max_tokens"`
		Stream    bool         `json:"stream"`
	}{model, system, messages, tools, 2048, true}
	body, err := json.Marshal(payload)
	if err != nil {
		return protocol.Message{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return protocol.Message{}, errors.New("cannot create Local Messages request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
		req.Header.Set("x-api-key", p.key)
	}
	res, err := p.client.Do(req)
	if err != nil {
		// Transport failures may include endpoint credentials or query strings.
		return protocol.Message{}, errors.New("could not connect to the Local Messages endpoint")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed || res.StatusCode == http.StatusNotImplemented {
		return protocol.Message{}, fmt.Errorf("the Direct local model or Messages endpoint is unavailable (HTTP %d). Select a server that supports Anthropic Messages in Settings → Setup → Local models", res.StatusCode)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return protocol.Message{}, fmt.Errorf("Local Messages request failed (HTTP %d)", res.StatusCode)
	}
	bodyReader := &io.LimitedReader{R: res.Body, N: maxResponse + 1}
	var message protocol.Message
	if strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
		message, err = readStream(bodyReader, stream)
	} else if json.NewDecoder(bodyReader).Decode(&message) != nil {
		err = errors.New("invalid response from the Local Messages endpoint")
	}
	if bodyReader.N == 0 {
		return protocol.Message{}, errors.New("Local Messages response exceeded the size limit")
	}
	if err == nil && (message.Role != "assistant" || len(message.Content) == 0) {
		err = errors.New("Local Messages response did not contain an assistant message")
	}
	return message, err
}

type streamBlock struct {
	initial                          map[string]json.RawMessage
	text, input, thinking, signature strings.Builder
	stopped                          bool
}

func (b *streamBlock) content() json.RawMessage {
	for name, value := range map[string]*strings.Builder{"text": &b.text, "thinking": &b.thinking, "signature": &b.signature} {
		if value.Len() > 0 {
			var old string
			_ = json.Unmarshal(b.initial[name], &old)
			b.initial[name] = raw(old + value.String())
		}
	}
	if b.input.Len() > 0 {
		b.initial["input"] = json.RawMessage(b.input.String())
	}
	return raw(b.initial)
}

func readStream(r io.Reader, emit func(json.RawMessage) error) (protocol.Message, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), maxResponse)
	blocks := make([]*streamBlock, 0)
	var msg protocol.Message
	var data bytes.Buffer
	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.HasPrefix(line, []byte("data:")) {
			value := bytes.TrimPrefix(line[len("data:"):], []byte(" "))
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(value)
		}
		if len(line) != 0 || data.Len() == 0 {
			continue
		}
		wire := append(json.RawMessage(nil), data.Bytes()...)
		data.Reset()
		var event struct {
			Type    string           `json:"type"`
			Index   int              `json:"index"`
			Message protocol.Message `json:"message"`
			Delta   struct {
				Type, Text, Thinking, Signature string
				PartialJSON                     string `json:"partial_json"`
				StopReason                      string `json:"stop_reason"`
			} `json:"delta"`
			Block map[string]json.RawMessage `json:"content_block"`
			Usage *protocol.Usage            `json:"usage"`
		}
		if json.Unmarshal(wire, &event) != nil {
			return msg, errors.New("invalid Local Messages stream event")
		}
		switch event.Type {
		case "message_start":
			msg = event.Message
		case "content_block_start":
			if event.Index != len(blocks) || event.Block == nil {
				return msg, errors.New("unexpected Local Messages content block")
			}
			blocks = append(blocks, &streamBlock{initial: event.Block})
		case "content_block_delta", "content_block_stop":
			if event.Index < 0 || event.Index >= len(blocks) || blocks[event.Index].stopped {
				return msg, errors.New("unexpected Local Messages content update")
			}
			b := blocks[event.Index]
			if event.Type == "content_block_stop" {
				b.stopped = true
			}
			b.text.WriteString(event.Delta.Text)
			b.input.WriteString(event.Delta.PartialJSON)
			b.thinking.WriteString(event.Delta.Thinking)
			b.signature.WriteString(event.Delta.Signature)
		case "message_delta":
			if event.Delta.StopReason != "" {
				msg.StopReason = event.Delta.StopReason
			}
			if event.Usage != nil {
				if msg.Usage == nil {
					msg.Usage = event.Usage
				} else {
					msg.Usage.OutputTokens = event.Usage.OutputTokens
				}
			}
		case "message_stop":
			content := make([]json.RawMessage, 0, len(blocks))
			for _, b := range blocks {
				block := b.content()
				if !b.stopped || block == nil {
					return msg, errors.New("incomplete Local Messages content block")
				}
				content = append(content, block)
			}
			msg.Content = raw(content)
			return msg, emit(wire)
		case "error":
			return msg, errors.New("Local Messages endpoint reported a stream error")
		default:
			continue
		}
		if err := emit(wire); err != nil {
			return msg, err
		}
	}
	return msg, errors.New("Local Messages stream ended before message_stop")
}

func raw(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}
