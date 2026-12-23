package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/katachinosekai/quill/internal/localagent"
	"github.com/katachinosekai/quill/internal/localmcp"
	"github.com/katachinosekai/quill/internal/localserver"
	"github.com/katachinosekai/quill/internal/session"
	"github.com/katachinosekai/quill/internal/transcript"
)

const (
	directLocalCommand = "local-agent"
	backendDirectLocal = "Direct local"
)

const directLocalBashUnavailable = "Native Bash is unavailable in Direct local sessions. It requires verified kmem authorization for each exact command."

var directLocalModes = []string{"default", "plan"}

type directLocalLaunch struct {
	Engine     localagent.Options
	MCP        []localmcp.Config
	Transcript string
	Route      string
}

type directLocalRecord struct {
	Type       string `json:"type"`
	Entrypoint string `json:"entrypoint"`
	Model      string `json:"model"`
	Endpoint   string `json:"endpoint"`
	Cwd        string `json:"cwd"`
}

func directLocalRoot() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, appID, "direct-local")
}

func (d *desk) directLocalFiles(id string) (log, history string, err error) {
	if d.cfg.DirectLocalRoot == "" || !sessionIDRe.MatchString(id) {
		return "", "", errors.New("cannot locate the Direct local session directory")
	}
	return filepath.Join(d.cfg.DirectLocalRoot, "sessions", id+".jsonl"),
		filepath.Join(d.cfg.DirectLocalRoot, "context", id+".json"), nil
}

func directLocalRoute(localModel string) string {
	return session.DirectLocalPrefix + session.LocalRoute(localModel)
}

func verifyDirectLocalHistory(log, history string, want directLocalRecord) error {
	_, err := os.Stat(log)
	if errors.Is(err, os.ErrNotExist) {
		if _, historyErr := os.Stat(history); !errors.Is(historyErr, os.ErrNotExist) {
			return errors.New("the Direct local session context is missing its provider record")
		}
	}
	return validateDirectLocalRecord(log, want)
}

func validateDirectLocalRecord(path string, want directLocalRecord) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("could not open the Direct local session record")
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	header, err := reader.ReadSlice('\n')
	var stored directLocalRecord
	if err != nil || json.Unmarshal(header, &stored) != nil {
		return errors.New("the Direct local session record could not be verified")
	}
	if stored != want {
		return errors.New("the Direct local model, server, or working folder changed. Start a fresh tab for the changed configuration")
	}
	return nil
}

func (d *desk) directLocalProcessOptions(s *deskSession) (session.Options, error) {
	if isHiddenSession(s) || s.remote != nil {
		return session.Options{}, errors.New("Direct local sessions require an Attended Desktop tab")
	}
	log, history, err := d.directLocalFiles(s.id)
	if err != nil {
		return session.Options{}, err
	}
	endpoint, model, key := session.LocalBaseURL(s.model), session.LocalModel(s.model), session.LocalAPIKey(s.model)
	if err := localserver.Validate(localserver.Config{URL: endpoint, Model: model, APIKey: key}); err != nil {
		return session.Options{}, fmt.Errorf("configure an Anthropic Messages endpoint for Direct local under Settings → Setup → Local models: %w", err)
	}
	if !filepath.IsAbs(s.cwd) {
		return session.Options{}, errors.New("choose an absolute working folder for the Direct local session")
	}
	if err := verifyDirectLocalHistory(log, history, directLocalHeader(s.model, endpoint, s.cwd)); err != nil {
		return session.Options{}, err
	}
	self, err := os.Executable()
	if err != nil {
		return session.Options{}, errors.New("could not locate the Direct local runtime")
	}
	prompt := "You are running in Quill Desktop. " + screenshotReplyHint + operatorRouteHint + " " + planFormatHint + " " + directLocalBashUnavailable
	if d.planFirst {
		prompt += " " + codexPlanHint
	}
	if d.buildGateOn() {
		prompt += " " + codexBuildGateHint
	}
	launch := directLocalLaunch{
		Engine: localagent.Options{
			Endpoint: endpoint, APIKey: key, Model: model, Cwd: s.cwd,
			SessionID: s.id, Mode: s.mode, HistoryPath: history, Prompt: prompt,
		},
		MCP: d.directMCPPreference()[s.id], Transcript: log, Route: s.model,
	}
	extension, err := d.directLocalExtension(s.id)
	if err != nil {
		return session.Options{}, err
	}
	extension.apply(&launch.Engine)
	data, err := json.Marshal(launch)
	if err != nil {
		return session.Options{}, errors.New("could not encode the Direct local session configuration")
	}
	return session.Options{
		Binary: self, Cwd: s.cwd, Model: s.model, Mode: s.mode,
		BridgeArgs:   []string{directLocalCommand},
		StartupInput: append(data, '\n'),
	}, nil
}

func directLocalHeader(route, endpoint, cwd string) directLocalRecord {
	return directLocalRecord{Type: transcript.DirectLocalEntrypoint, Entrypoint: transcript.DirectLocalEntrypoint, Model: route, Endpoint: endpoint, Cwd: cwd}
}

func openDirectLocalTranscript(launch directLocalLaunch) (*os.File, error) {
	header := directLocalHeader(launch.Route, launch.Engine.Endpoint, launch.Engine.Cwd)
	if err := os.MkdirAll(filepath.Dir(launch.Transcript), 0700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(launch.Engine.HistoryPath), 0700); err != nil {
		return nil, err
	}
	if err := verifyDirectLocalHistory(launch.Transcript, launch.Engine.HistoryPath, header); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(launch.Transcript, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		if err := validateDirectLocalRecord(launch.Transcript, header); err != nil {
			return nil, err
		}
		return os.OpenFile(launch.Transcript, os.O_WRONLY|os.O_APPEND, 0600)
	}
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(f).Encode(header); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func runDirectLocalAgent(args []string, in io.Reader, out, errOut io.Writer) int {
	reader := bufio.NewReaderSize(in, 1<<20)
	data, err := reader.ReadSlice('\n')
	var launch directLocalLaunch
	if len(args) != 0 || err != nil || json.Unmarshal(data, &launch) != nil ||
		!session.DirectLocalModel(launch.Route) || launch.Transcript == "" || launch.Engine.HistoryPath == "" {
		fmt.Fprintln(errOut, "Direct local session configuration is unavailable.")
		return 2
	}
	file, err := openDirectLocalTranscript(launch)
	if err != nil {
		fmt.Fprintln(errOut, "Could not open the Direct local transcript.")
		return 1
	}
	defer file.Close()
	recorder := &directLocalTranscript{file: file, cwd: launch.Engine.Cwd}
	input := &directLocalInput{reader: reader, history: recorder}
	output := &directLocalOutput{out: out, history: recorder}
	closeMCP := connectDirectMCP(&launch, output)
	defer closeMCP()
	if err := localagent.Run(launch.Engine, input, output); err != nil {
		fmt.Fprintln(errOut, "The Direct local runtime stopped. Check the model server under Settings → Setup → Local models and restart the session.")
		return 1
	}
	return 0
}

type directLocalTranscript struct {
	mu   sync.Mutex
	file io.Writer
	cwd  string
}

func (r *directLocalTranscript) record(record map[string]json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	record["cwd"], _ = json.Marshal(r.cwd)
	record["entrypoint"], _ = json.Marshal(transcript.DirectLocalEntrypoint)
	record["timestamp"], _ = json.Marshal(time.Now())
	return json.NewEncoder(r.file).Encode(record)
}

type directLocalInput struct {
	reader  *bufio.Reader
	history *directLocalTranscript
	pending []byte
}

func (r *directLocalInput) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.pending) == 0 {
		line, err := r.reader.ReadBytes('\n')
		if err != nil {
			return 0, err
		}
		var record map[string]json.RawMessage
		if json.Unmarshal(line, &record) == nil && string(record["type"]) == `"user"` {
			if err := r.history.record(record); err != nil {
				return 0, err
			}
		}
		r.pending = line
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

type directLocalOutput struct {
	out     io.Writer
	history *directLocalTranscript
	pending []byte
}

// Write saves durable events before forwarding them to Desktop. Connection
// control replies and live frames are ephemeral.
func (r *directLocalOutput) Write(p []byte) (int, error) {
	r.pending = append(r.pending, p...)
	for {
		line, tail, ok := bytes.Cut(r.pending, []byte{'\n'})
		if !ok {
			break
		}
		var record map[string]json.RawMessage
		if json.Unmarshal(line, &record) == nil {
			switch string(record["type"]) {
			case `"system"`:
				if string(record["subtype"]) != `"init"` || len(record["permissionMode"]) == 0 {
					break
				}
				record["type"] = json.RawMessage(`"permission-mode"`)
				if err := r.history.record(record); err != nil {
					return 0, err
				}
			case `"user"`, `"assistant"`, `"result"`, `"permission-mode"`, `"tool_activity"`:
				if err := r.history.record(record); err != nil {
					return 0, err
				}
			}
		}
		if _, err := r.out.Write(r.pending[:len(line)+1]); err != nil {
			return 0, err
		}
		r.pending = tail
	}
	return len(p), nil
}
