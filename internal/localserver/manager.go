// Package localserver manages OpenAI-compatible servers for local sessions.
package localserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"sync"
	"time"
)

const (
	startupTimeout = 3 * time.Minute
	probeTimeout   = 2 * time.Second
	probeInterval  = 150 * time.Millisecond
)

var errClosed = errors.New("the local server manager is closed")

// Manager shares servers across sessions and owns only the processes it starts.
// Its zero value is ready to use.
type Manager struct {
	mu      sync.Mutex
	servers map[string]*server
	closed  bool
}

type server struct {
	endpoint endpoint
	cancel   context.CancelFunc
	ready    chan struct{}
	done     chan struct{}

	// The manager mutex protects these fields.
	refs   int
	err    error
	exited <-chan struct{}
}

// Lease holds one session's reference to a ready server.
type Lease struct {
	manager  *Manager
	server   *server
	released bool // protected by the manager mutex
}

// Acquire waits for the exact model and returns a lease that must be released.
// Cancellation drops this caller's reference without interrupting other callers.
func (m *Manager) Acquire(ctx context.Context, cfg Config) (*Lease, error) {
	endpoint, err := parseConfig(cfg)
	if err != nil {
		return nil, err
	}
	item, err := m.reference(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
	case <-item.ready:
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	err = ctx.Err()
	if err == nil {
		switch {
		case m.closed:
			err = errClosed
		case item.err != nil:
			err = item.err
		case exited(item):
			err = errors.New("the local server exited before it could be acquired")
		}
	}
	if err != nil {
		unreference(item)
		return nil, err
	}
	return &Lease{manager: m, server: item}, nil
}

func (m *Manager) reference(ctx context.Context, endpoint endpoint) (*server, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, errClosed
		}
		item := m.servers[endpoint.modelsURL]
		if item == nil {
			lifetime, cancel := context.WithCancel(context.Background())
			item = &server{endpoint: endpoint, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), refs: 1}
			if m.servers == nil {
				m.servers = make(map[string]*server)
			}
			m.servers[endpoint.modelsURL] = item
			go m.run(lifetime, item)
			m.mu.Unlock()
			return item, nil
		}
		if item.refs > 0 && !exited(item) {
			if !item.endpoint.matches(endpoint) {
				m.mu.Unlock()
				return nil, errors.New("the server endpoint is already in use by a different local session configuration")
			}
			item.refs++
			m.mu.Unlock()
			return item, nil
		}
		m.mu.Unlock()
		// Wait for the previous child to be reaped before trying the same address.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-item.done:
		}
	}
}

// Release drops this session's reference. The final reference stops a managed
// server and leaves an externally started server running.
func (l *Lease) Release() {
	if l == nil || l.manager == nil {
		return
	}
	l.manager.mu.Lock()
	defer l.manager.mu.Unlock()
	if !l.released {
		l.released = true
		unreference(l.server)
	}
}

func unreference(item *server) {
	item.refs--
	if item.refs == 0 {
		item.cancel()
	}
}

// Alive reports whether the lease is still active and a managed child is alive.
func (l *Lease) Alive() bool {
	if l == nil || l.manager == nil {
		return false
	}
	l.manager.mu.Lock()
	defer l.manager.mu.Unlock()
	return !l.released && !l.manager.closed && !exited(l.server)
}

func exited(item *server) bool {
	select {
	case <-item.exited:
		return true
	default:
		return false
	}
}

// HasManagedServers reports whether a local child is starting or running.
// An available server started outside Quill does not participate in reload.
func (m *Manager) HasManagedServers() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, item := range m.servers {
		if item.endpoint.Executable == "" {
			continue
		}
		select {
		case <-item.ready:
			if item.exited != nil && !exited(item) {
				return true
			}
		default:
			return true
		}
	}
	return false
}

// Close stops managed servers, waits for cleanup, and invalidates all leases.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	stopping := make([]<-chan struct{}, 0, len(m.servers))
	for _, item := range m.servers {
		item.cancel()
		stopping = append(stopping, item.done)
	}
	m.mu.Unlock()
	for _, done := range stopping {
		<-done
	}
}

func (m *Manager) run(ctx context.Context, item *server) {
	err := m.serve(ctx, item)
	item.cancel()
	m.mu.Lock()
	delete(m.servers, item.endpoint.modelsURL)
	if err != nil {
		item.err = err
		close(item.ready)
	}
	close(item.done)
	m.mu.Unlock()
}

func (m *Manager) serve(ctx context.Context, item *server) error {
	e := item.endpoint
	startup, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	status, err := e.probe(startup)
	if err == nil {
		cancel()
		m.markReady(item, nil)
		<-ctx.Done()
		return nil
	}
	if status != 0 || e.Executable == "" {
		return err
	}
	if err := startup.Err(); err != nil {
		return err
	}
	if err := e.checkPortAvailable(); err != nil {
		return err
	}
	args := make([]string, 0, len(e.Args)+4)
	args = append(args, e.Args...)
	args = append(args, "--host", e.host, "--port", e.port)
	cmd := exec.CommandContext(ctx, e.Executable, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the local server: %w", err)
	}
	var waitErr error
	done := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(done)
		cancel()
	}()
	defer func() {
		item.cancel()
		<-done
	}()
	if err := e.waitReady(startup); err != nil {
		select {
		case <-done:
			return processExitError(waitErr)
		default:
			return err
		}
	}
	cancel()
	select {
	case <-done:
		return processExitError(waitErr)
	default:
	}
	m.markReady(item, done)
	select {
	case <-ctx.Done():
	case <-done:
	}
	return nil
}

func processExitError(err error) error {
	if err != nil {
		return fmt.Errorf("the local server exited before it was ready: %w", err)
	}
	return errors.New("the local server exited before it was ready")
}

func (m *Manager) markReady(item *server, done <-chan struct{}) {
	m.mu.Lock()
	item.exited = done
	close(item.ready)
	m.mu.Unlock()
}

func (e endpoint) waitReady(ctx context.Context) error {
	ticker := time.NewTicker(probeInterval)
	defer ticker.Stop()
	var lastResponseErr error
	for {
		status, err := e.probe(ctx)
		if err == nil || status == http.StatusUnauthorized || status == http.StatusForbidden {
			return err
		}
		if status != 0 {
			lastResponseErr = err
		}
		select {
		case <-ctx.Done():
			if lastResponseErr != nil {
				return fmt.Errorf("waiting for the local server: %w (%v)", ctx.Err(), lastResponseErr)
			}
			return fmt.Errorf("waiting for the local server: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
