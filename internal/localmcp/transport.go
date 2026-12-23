package localmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type httpTransport struct {
	client  *http.Client
	url     string
	token   string
	session string
	version string
}

func newHTTPTransport(url, token string) *httpTransport {
	dial := &net.Dialer{Timeout: 5 * time.Second}
	return &httpTransport{url: url, token: token, client: &http.Client{
		Transport: &http.Transport{DialContext: dial.DialContext, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 45 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (h *httpTransport) request(ctx context.Context, method string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, h.url, body)
	if err != nil {
		return nil, errors.New("invalid MCP endpoint")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if h.token != "" {
		req.Header.Set("Authorization", "Bearer "+h.token)
	}
	if h.session != "" {
		req.Header.Set("Mcp-Session-Id", h.session)
	}
	if h.version != "" {
		req.Header.Set("MCP-Protocol-Version", h.version)
	}
	response, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("connection to the MCP endpoint failed")
	}
	return response, nil
}

func (h *httpTransport) exchange(ctx context.Context, request wireRequest) (wireResponse, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return wireResponse{}, err
	}
	resp, err := h.request(ctx, http.MethodPost, bytes.NewReader(body))
	if err != nil {
		return wireResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return wireResponse{}, fmt.Errorf("MCP endpoint returned HTTP %d", resp.StatusCode)
	}
	if request.Method == "initialize" {
		h.session = resp.Header.Get("Mcp-Session-Id")
	}
	if request.ID == 0 {
		return wireResponse{}, nil
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	reader := io.LimitReader(resp.Body, maxMessage)
	if media == "text/event-stream" {
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 4096), maxMessage)
		var data []byte
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				var msg wireResponse
				if json.Unmarshal(data, &msg) == nil && msg.ID == request.ID {
					return msg, nil
				}
				data = data[:0]
			} else if value, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimPrefix(value, " ")...)
				data = append(data, '\n')
			}
		}
		if err := scanner.Err(); err != nil {
			return wireResponse{}, err
		}
		return wireResponse{}, errors.New("the MCP event stream ended without a response")
	}
	var out wireResponse
	err = json.NewDecoder(reader).Decode(&out)
	return out, err
}

func (h *httpTransport) close() {
	defer h.client.CloseIdleConnections()
	if h.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if resp, err := h.request(ctx, http.MethodDelete, nil); err == nil {
		resp.Body.Close()
	}
}

type stdioTransport struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	done     chan struct{}
	messages chan []byte
	stop     sync.Once
	quit     chan struct{}
}

func newStdioTransport(cwd string, cfg Config) (*stdioTransport, error) {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Dir = cwd
	names := []string{"HOME", "PATH", "LANG", "LC_ALL", "TMPDIR", "SystemRoot", "USERPROFILE", "APPDATA", "LOCALAPPDATA"}
	names = append(names, cfg.Env...)
	seen := make(map[string]bool)
	cmd.Env = []string{}
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok && !seen[name] {
			cmd.Env = append(cmd.Env, name+"="+value)
			seen[name] = true
		}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, errors.New("could not start the configured MCP executable")
	}
	s := &stdioTransport{cmd: cmd, stdin: stdin, done: make(chan struct{}), quit: make(chan struct{}), messages: make(chan []byte, 8)}
	go func() {
		defer close(s.done)
		defer close(s.messages)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), maxMessage)
		for scanner.Scan() {
			select {
			case s.messages <- bytes.Clone(scanner.Bytes()):
			case <-s.quit:
				return
			}
		}
	}()
	return s, nil
}

func (s *stdioTransport) exchange(ctx context.Context, request wireRequest) (wireResponse, error) {
	sent := make(chan error, 1)
	go func() { sent <- json.NewEncoder(s.stdin).Encode(request) }()
	select {
	case <-ctx.Done():
		s.close()
		return wireResponse{}, ctx.Err()
	case err := <-sent:
		if err != nil || request.ID == 0 {
			return wireResponse{}, err
		}
	}
	for {
		select {
		case <-ctx.Done():
			s.close()
			return wireResponse{}, ctx.Err()
		case line, ok := <-s.messages:
			if !ok {
				return wireResponse{}, errors.New("the MCP executable exited without a response")
			}
			var result wireResponse
			if json.Unmarshal(line, &result) == nil && result.ID == request.ID && (len(result.Result) > 0 || result.Error != nil) {
				return result, nil
			}
		}
	}
}

func (s *stdioTransport) close() {
	s.stop.Do(func() {
		close(s.quit)
		s.stdin.Close()
		select {
		case <-s.done:
		case <-time.After(500 * time.Millisecond):
		}
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	})
}
