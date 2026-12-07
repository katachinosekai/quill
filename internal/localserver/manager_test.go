package localserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name, url, exe string
		args           []string
		valid          bool
	}{
		{name: "external TLS", url: "https://local.example/v1/", valid: true},
		{name: "managed IPv4", url: "http://127.0.0.1:31000/v1", exe: "server", args: []string{"--model", "/some/model.gguf"}, valid: true},
		{name: "managed model shorthand", url: "http://127.0.0.1:31000/v1", exe: "server", args: []string{"-hf", "organization/model"}, valid: true},
		{name: "managed IPv6", url: "http://[::1]:31000", exe: "server", valid: true},
		{name: "managed hostname", url: "http://localhost:31000", exe: "server"},
		{name: "managed public host", url: "http://0.0.0.0:31000", exe: "server"},
		{name: "managed TLS", url: "https://127.0.0.1:31000", exe: "server"},
		{name: "managed default port", url: "http://127.0.0.1", exe: "server"},
		{name: "managed port zero", url: "http://127.0.0.1:0", exe: "server"},
		{name: "managed flag override", url: "http://127.0.0.1:31000", exe: "server", args: []string{"--host=0.0.0.0"}},
		{name: "managed flag terminator", url: "http://127.0.0.1:31000", exe: "server", args: []string{"--"}},
		{name: "managed short flag override", url: "http://127.0.0.1:31000", exe: "server", args: []string{"-p31001"}},
		{name: "embedded credentials", url: "https://user:secret@local.example"},
		{name: "query", url: "https://local.example/v1?api_key=secret"},
		{name: "external reverse proxy", url: "https://local.example/other", valid: true},
		{name: "external unclean path", url: "https://local.example/other/../escape"},
		{name: "managed reverse proxy", url: "http://127.0.0.1:31000/other", exe: "server"},
		{name: "external args", url: "http://127.0.0.1:31000", args: []string{"--model", "local"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(Config{URL: tt.url, Model: "local", Executable: tt.exe, Args: tt.args})
			if (err == nil) != tt.valid {
				t.Fatalf("Validate returned %v, want valid=%v", err, tt.valid)
			}
		})
	}
}

func TestExternalReuseAndExactModel(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer test-key" ||
			r.Header.Get("x-api-key") != "test-key" || r.Header.Get("anthropic-version") != "2023-06-01" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		io.WriteString(w, `{"data":[{"id":"local"},{"id":"another"}]}`)
	}))
	t.Cleanup(server.Close)
	var manager Manager
	t.Cleanup(manager.Close)
	ctx := testContext(t)
	cfg := Config{URL: server.URL + "/v1/", Model: "local", APIKey: "test-key", Executable: "unavailable-executable"}
	first, err := manager.Acquire(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Release)
	cfg.URL = server.URL
	second, err := manager.Acquire(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Release)
	if manager.HasManagedServers() {
		t.Fatal("an external server should not block reload")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("shared leases sent %d probes", got)
	}
	cfg.Model = "LOCAL"
	if _, err := manager.Acquire(ctx, cfg); err == nil || !strings.Contains(err.Error(), "different local session") {
		t.Fatalf("competing config returned %v", err)
	}
	first.Release()
	first.Release()
	if first.Alive() || !second.Alive() {
		t.Fatal("releasing the first lease affected the wrong lease")
	}
	second.Release()
	if _, err := manager.Acquire(ctx, cfg); err == nil || !strings.Contains(err.Error(), `does not list model "LOCAL"`) {
		t.Fatalf("wrong model returned %v", err)
	}
	cfg.Model, cfg.APIKey = "local", "wrong"
	if _, err := manager.Acquire(ctx, cfg); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("wrong API key returned %v", err)
	}
	manager.Close()
	res, err := http.Get(server.URL)
	if err != nil {
		t.Fatalf("external server stopped after Close: %v", err)
	}
	res.Body.Close()
}

func TestProbeDoesNotFollowRedirect(t *testing.T) {
	var redirected atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Store(true)
	}))
	t.Cleanup(destination.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	t.Cleanup(server.Close)
	var manager Manager
	t.Cleanup(manager.Close)
	if _, err := manager.Acquire(testContext(t), Config{URL: server.URL, Model: "local", APIKey: "test-key"}); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("redirect returned %v", err)
	}
	if redirected.Load() {
		t.Fatal("probe followed a redirect")
	}
}

func TestExternalReverseProxyPaths(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/one/v1/models":
			io.WriteString(w, `{"data":[{"id":"first"}]}`)
		case "/two%20models/v1/models":
			io.WriteString(w, `{"data":[{"id":"second"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	var manager Manager
	t.Cleanup(manager.Close)
	ctx := testContext(t)
	first, err := manager.Acquire(ctx, Config{URL: server.URL + "/one/", Model: "first"})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := manager.Acquire(ctx, Config{URL: server.URL + "/two%20models/v1/", Model: "second"})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
}

func TestAcquireCancellationPreservesOtherWaiter(t *testing.T) {
	request := make(chan struct{}, 2)
	ready := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request <- struct{}{}
		select {
		case <-ready:
			io.WriteString(w, `{"data":[{"id":"local"}]}`)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	var manager Manager
	t.Cleanup(manager.Close)
	ctx := testContext(t)
	firstCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cfg := Config{URL: server.URL, Model: "local"}
	first := make(chan error, 1)
	go func() {
		lease, err := manager.Acquire(firstCtx, cfg)
		lease.Release()
		first <- err
	}()
	select {
	case <-request:
	case <-ctx.Done():
		t.Fatal("first acquisition never probed")
	}
	type result struct {
		lease *Lease
		err   error
	}
	second := make(chan result, 1)
	go func() {
		lease, err := manager.Acquire(ctx, cfg)
		second <- result{lease: lease, err: err}
	}()
	e, err := parseConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func() bool {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		item := manager.servers[e.modelsURL]
		return item != nil && item.refs == 2
	})
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter returned %v", err)
	}
	close(ready)
	acquired := <-second
	defer acquired.lease.Release()
	if acquired.err != nil || !acquired.lease.Alive() {
		t.Fatalf("remaining waiter failed: %v", acquired.err)
	}
	if len(request) != 0 {
		t.Fatal("in-flight acquisitions were not shared")
	}
}

func TestManagedLifecycle(t *testing.T) {
	cfg := helperConfig(t, "serve")
	var manager Manager
	t.Cleanup(manager.Close)
	ctx := testContext(t)
	first, err := manager.Acquire(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.Acquire(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	first.Release()
	if !second.Alive() {
		t.Fatal("managed child stopped with a session still using it")
	}
	if !manager.HasManagedServers() {
		t.Fatal("a managed child should block reload while leased")
	}
	second.Release()
	if second.Alive() {
		t.Fatal("released lease is alive")
	}
	last, err := manager.Acquire(ctx, cfg)
	if err != nil {
		t.Fatalf("reacquire after releasing last reference: %v", err)
	}
	if last.server == second.server || !last.Alive() {
		t.Fatal("reacquisition did not start a fresh child")
	}
	manager.Close()
	if last.Alive() {
		t.Fatal("Close did not invalidate the lease")
	}
	if manager.HasManagedServers() {
		t.Fatal("the manager should allow reload once the child is reaped")
	}
	e, _ := parseConfig(cfg)
	if err := e.checkPortAvailable(); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Acquire(ctx, cfg); !errors.Is(err, errClosed) {
		t.Fatalf("closed manager returned %v", err)
	}
}

func TestManagedCancellationAndEarlyExit(t *testing.T) {
	t.Run("pending cancellation", func(t *testing.T) {
		cfg := helperConfig(t, "wrong-model")
		var manager Manager
		t.Cleanup(manager.Close)
		ctx := testContext(t)
		acquireCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		acquired := make(chan error, 1)
		go func() {
			lease, err := manager.Acquire(acquireCtx, cfg)
			lease.Release()
			acquired <- err
		}()
		e, _ := parseConfig(cfg)
		await(t, ctx, func() bool {
			status, _ := e.probe(ctx)
			return status == http.StatusOK
		})
		cancel()
		if err := <-acquired; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled acquisition returned %v", err)
		}
		manager.Close()
		if err := e.checkPortAvailable(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("exit before readiness", func(t *testing.T) {
		cfg := helperConfig(t, "exit")
		var manager Manager
		t.Cleanup(manager.Close)
		if _, err := manager.Acquire(testContext(t), cfg); err == nil || !strings.Contains(err.Error(), "exited before it was ready") {
			t.Fatalf("early-exiting child returned %v", err)
		}
	})
	t.Run("exit after readiness", func(t *testing.T) {
		cfg := helperConfig(t, "serve")
		var manager Manager
		t.Cleanup(manager.Close)
		ctx := testContext(t)
		lease, err := manager.Acquire(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Release()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL+"/quit", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := probeClient.Do(req)
		if err == nil {
			res.Body.Close()
		}
		await(t, ctx, func() bool { return !lease.Alive() })
	})
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func await(t *testing.T, ctx context.Context, condition func() bool) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for condition")
		case <-ticker.C:
		}
	}
}

func helperConfig(t *testing.T, mode string) Config {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUILL_LOCALSERVER_TEST_MODE", mode)
	return Config{URL: "http://" + address, Model: "local", APIKey: "test-key", Executable: exe, Args: []string{"helper argument"}}
}

func TestMain(m *testing.M) {
	mode := os.Getenv("QUILL_LOCALSERVER_TEST_MODE")
	if mode == "" {
		os.Exit(m.Run())
	}
	if mode == "exit" || len(os.Args) != 6 || os.Args[1] != "helper argument" || os.Args[2] != "--host" || os.Args[4] != "--port" {
		os.Exit(1)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/quit" {
			os.Exit(0)
		}
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		model := "local"
		if mode == "wrong-model" {
			model = "other"
		}
		fmt.Fprintf(w, `{"data":[{"id":%q}]}`, model)
	})
	if err := http.ListenAndServe(net.JoinHostPort(os.Args[3], os.Args[5]), handler); err != nil {
		os.Exit(1)
	}
}
