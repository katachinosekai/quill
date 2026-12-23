// Package localmcp connects Quill-owned local agents to explicitly selected MCP servers.
package localmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const protocolVersion = "2025-11-25"
const maxMessage = 2 << 20

type Config struct {
	Name     string   `json:"name"`
	URL      string   `json:"url,omitempty"`
	Command  string   `json:"command,omitempty"`
	Args     []string `json:"args,omitempty"`
	TokenEnv string   `json:"tokenEnv,omitempty"`
	Env      []string `json:"env,omitempty"`
}

var (
	namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,39}$`)
	envPattern  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	toolPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,100}$`)
)

func (c Config) Validate() error {
	if !namePattern.MatchString(c.Name) {
		return errors.New("enter an MCP name using letters, numbers, hyphens, or underscores")
	}
	if (c.URL == "") == (c.Command == "") {
		return errors.New("choose exactly one MCP endpoint or executable")
	}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
			return errors.New("enter an MCP endpoint without embedded credentials, query parameters, or a fragment")
		}
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "https" && !(u.Scheme == "http" && ip != nil && ip.IsLoopback()) {
			return errors.New("use HTTPS or HTTP on a literal loopback address")
		}
		if len(c.Args) != 0 || len(c.Env) != 0 || c.TokenEnv != "" && !envPattern.MatchString(c.TokenEnv) {
			return errors.New("the HTTP server accepts an optional token environment variable")
		}
		return nil
	}
	if !filepath.IsAbs(c.Command) || strings.ContainsAny(c.Command, "\x00\r\n") || c.TokenEnv != "" {
		return errors.New("enter an absolute executable path for the stdio server")
	}
	for _, s := range c.Args {
		if strings.ContainsRune(s, 0) {
			return errors.New("a server argument contains a NUL byte")
		}
	}
	for _, name := range c.Env {
		if !envPattern.MatchString(name) {
			return errors.New("enter environment variable names without values")
		}
	}
	return nil
}

type transport interface {
	exchange(context.Context, wireRequest) (wireResponse, error)
	close()
}

type wireRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type wireResponse struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code int `json:"code"`
	} `json:"error"`
}

type Client struct {
	wire transport
	mu   sync.Mutex
	next uint64
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Open honors only caller-supplied, user-approved configuration. It does not
// scan project files or inherit application credentials into stdio servers.
func Open(ctx context.Context, cwd string, cfg Config) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	var t transport
	if cfg.URL != "" {
		token := ""
		if cfg.TokenEnv != "" {
			token = os.Getenv(cfg.TokenEnv)
			if token == "" {
				return nil, errors.New("the configured MCP token environment variable is empty")
			}
		}
		t = newHTTPTransport(cfg.URL, token)
	} else {
		var err error
		t, err = newStdioTransport(cwd, cfg)
		if err != nil {
			return nil, err
		}
	}
	c := &Client{wire: t}
	startCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var init struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
	}
	if err := c.call(startCtx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "Quill Desktop", "version": "1"},
	}, &init); err != nil {
		c.Close()
		return nil, err
	}
	switch init.ProtocolVersion {
	case "2025-03-26", "2025-06-18", protocolVersion:
	default:
		c.Close()
		return nil, errors.New("the MCP server returned an unsupported protocol version")
	}
	if _, ok := init.Capabilities["tools"]; !ok {
		c.Close()
		return nil, errors.New("the MCP server does not advertise tools")
	}
	if h, ok := t.(*httpTransport); ok {
		h.version = init.ProtocolVersion
	}
	if _, err := t.exchange(startCtx, wireRequest{JSONRPC: "2.0", Method: "notifications/initialized"}); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) Close() { c.wire.close() }

func (c *Client) call(ctx context.Context, method string, params any, dst any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	r, err := c.wire.exchange(ctx, wireRequest{JSONRPC: "2.0", ID: c.next, Method: method, Params: params})
	if err != nil {
		return err
	}
	if r.ID != c.next {
		return errors.New("the MCP response ID did not match")
	}
	if r.Error != nil {
		return fmt.Errorf("MCP %s failed (code %d)", method, r.Error.Code)
	}
	if err := json.Unmarshal(r.Result, dst); err != nil {
		return fmt.Errorf("invalid MCP %s response", method)
	}
	return nil
}

func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var result []Tool
	seen := make(map[string]bool)
	cursor := ""
	for range 16 {
		params := map[string]string{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := c.call(ctx, "tools/list", params, &page); err != nil {
			return nil, err
		}
		for _, tool := range page.Tools {
			if !toolPattern.MatchString(tool.Name) || seen[tool.Name] || !isObject(tool.InputSchema) {
				return nil, errors.New("the MCP server returned an invalid or duplicate tool")
			}
			seen[tool.Name] = true
			result = append(result, tool)
		}
		if page.NextCursor == "" {
			return result, nil
		}
		if len(result) >= 256 || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return nil, errors.New("the MCP tool list exceeded the discovery limit")
}

func isObject(raw json.RawMessage) bool {
	var o map[string]json.RawMessage
	return json.Unmarshal(raw, &o) == nil && o != nil
}

func (c *Client) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if !toolPattern.MatchString(name) || !isObject(args) {
		return "", errors.New("invalid MCP tool name or arguments")
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &result); err != nil {
		return "", err
	}
	var parts []string
	for _, p := range result.Content {
		if p.Type == "text" && p.Text != "" {
			parts = append(parts, p.Text)
		}
	}
	if len(parts) == 0 && len(result.Structured) > 0 && string(result.Structured) != "null" {
		parts = append(parts, string(result.Structured))
	}
	text := strings.Join(parts, "\n")
	if result.IsError {
		if text == "" {
			text = "the MCP tool reported an error"
		}
		return "", errors.New(text)
	}
	if text == "" && len(result.Content) > 0 {
		return "", errors.New("the MCP tool returned media or resources this local tool runner cannot display")
	}
	return text, nil
}
