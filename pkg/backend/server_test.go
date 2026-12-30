package backend

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/pkg/reconcile"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// httpClient is the HTTP client type the tests build for the private endpoint.
type httpClient = http.Client

func newHTTPClient(config *tls.Config) *http.Client {
	return &http.Client{Transport: &http.Transport{TLSClientConfig: config}}
}

// roundRecorder records every round the endpoint runs and can fail or hook it.
type roundRecorder struct {
	mu       sync.Mutex
	requests []reconcile.Request
	err      error
	onRound  func(context.Context, reconcile.Request)
}

func (r *roundRecorder) Reconcile(ctx context.Context, request reconcile.Request) error {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	hook := r.onRound
	err := r.err
	r.mu.Unlock()
	if hook != nil {
		hook(ctx, request)
	}
	return err
}

func (r *roundRecorder) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *roundRecorder) Requests() []reconcile.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]reconcile.Request(nil), r.requests...)
}

// bareServer builds a Server without loading TLS material, so the handler tests
// can set readiness and stopping explicitly.
func bareServer(runner RoundRunner) *Server {
	server := &Server{
		address: DefaultAddress,
		runner:  runner,
		log:     slog.New(slog.DiscardHandler),
	}
	server.handler = server.routes()
	return server
}

// triggerJSON encodes one trigger body.
func triggerJSON(t *testing.T, request ReconcileRequest) string {
	t.Helper()
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("encode the trigger: %v", err)
	}
	return string(encoded)
}

// failureCode reads the stable code of one error answer.
func failureCode(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	body := struct {
		Code string `json:"code"`
	}{}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode the failure body %q: %v", response.Body.String(), err)
	}
	return body.Code
}

// TestReadyzReportsAcceptance verifies GET /readyz's answers without a
// business write (KOSD-C-109).
func TestReadyzReportsAcceptance(t *testing.T) {
	rounder := &roundRecorder{}
	server := bareServer(rounder)

	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz answered %d before the endpoint is serving, want 503", response.Code)
	}
	if code := failureCode(t, response); code != CodeReconcileUnavailable {
		t.Errorf("not-ready readyz code = %q, want %q", code, CodeReconcileUnavailable)
	}

	server.ready.Store(true)
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("readyz answered %d while accepting rounds, want 204", response.Code)
	}
	if rounder.Calls() != 0 {
		t.Fatalf("readyz ran %d reconcile rounds", rounder.Calls())
	}

	server.stopping.Store(true)
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz answered %d while stopping, want 503", response.Code)
	}

	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/readyz", nil))
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /readyz answered %d, want 405", response.Code)
	}
}

// TestReconcileRunsInScopeRounds verifies the managed entry class and the
// observed application class are accepted and mapped to the controller's
// reconcile request (KOSD-C-109).
func TestReconcileRunsInScopeRounds(t *testing.T) {
	rounder := &roundRecorder{}
	server := bareServer(rounder)
	server.ready.Store(true)

	cases := []struct {
		trigger ReconcileRequest
		want    reconcile.Request
	}{
		{
			trigger: ReconcileRequest{
				Group: dock.APIGroup, Resource: dock.EntryResource, Namespace: "apps", Name: "desktop",
			},
			want: reconcile.Request{Kind: dock.EntryKind, Namespace: "apps", Name: "desktop"},
		},
		{
			trigger: ReconcileRequest{
				Group: api.Group, Resource: applicationResource, Namespace: "apps", Name: "media",
			},
			want: reconcile.Request{Kind: dock.ApplicationKind, Namespace: "apps", Name: "media"},
		},
	}
	for _, test := range cases {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/reconcile",
			strings.NewReader(triggerJSON(t, test.trigger)))
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusNoContent {
			t.Fatalf("in-scope trigger %+v answered %d, want 204", test.trigger, response.Code)
		}
	}
	requests := rounder.Requests()
	if len(requests) != len(cases) {
		t.Fatalf("rounds run = %d, want %d", len(requests), len(cases))
	}
	for index, test := range cases {
		if requests[index] != test.want {
			t.Fatalf("round %d request = %+v, want %+v", index, requests[index], test.want)
		}
	}
}

// TestReconcileRejectsOutOfScopeResources verifies a target class outside the
// entry controller's range answers 403 and runs nothing (KOSD-C-109).
func TestReconcileRejectsOutOfScopeResources(t *testing.T) {
	triggers := []ReconcileRequest{
		{Group: dock.APIGroup, Resource: "applications", Namespace: "apps", Name: "media"},
		{Group: api.Group, Resource: dock.EntryResource, Namespace: "apps", Name: "desktop"},
		{Group: "", Resource: "events", Namespace: "apps", Name: "event"},
		{Group: "notification.kos.tsic.top", Resource: "channels", Name: "hooks"},
	}
	for _, trigger := range triggers {
		rounder := &roundRecorder{}
		server := bareServer(rounder)
		server.ready.Store(true)
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/reconcile",
			strings.NewReader(triggerJSON(t, trigger)))
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("out-of-scope trigger %+v answered %d, want 403", trigger, response.Code)
		}
		if code := failureCode(t, response); code != CodeReconcileForbidden {
			t.Errorf("out-of-scope code = %q, want %q", code, CodeReconcileForbidden)
		}
		if rounder.Calls() != 0 {
			t.Fatalf("out-of-scope trigger %+v ran %d rounds", trigger, rounder.Calls())
		}
	}
}

// TestReconcileRejectsInvalidRequests verifies malformed bodies and a missing
// namespace are refused before any round runs (KOSD-C-109).
func TestReconcileRejectsInvalidRequests(t *testing.T) {
	bodies := map[string]string{
		"malformed JSON":    `{`,
		"unknown field":     `{"group":"desktop.kos.tsic.top","resource":"desktopentries","namespace":"apps","name":"desktop","extra":true}`,
		"missing resource":  `{"group":"desktop.kos.tsic.top","namespace":"apps","name":"desktop"}`,
		"missing name":      `{"group":"desktop.kos.tsic.top","resource":"desktopentries","namespace":"apps"}`,
		"trailing content":  `{"group":"desktop.kos.tsic.top","resource":"desktopentries","namespace":"apps","name":"desktop"}{}`,
		"missing namespace": `{"group":"desktop.kos.tsic.top","resource":"desktopentries","name":"desktop"}`,
		"blank resource":    `{"group":"desktop.kos.tsic.top","resource":"  ","namespace":"apps","name":"desktop"}`,
		"blank name":        `{"group":"desktop.kos.tsic.top","resource":"desktopentries","namespace":"apps","name":"  "}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			rounder := &roundRecorder{}
			server := bareServer(rounder)
			server.ready.Store(true)
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/reconcile", strings.NewReader(body))
			server.Handler().ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("invalid body answered %d, want 400", response.Code)
			}
			if code := failureCode(t, response); code != CodeReconcileInvalid {
				t.Errorf("invalid body code = %q, want %q", code, CodeReconcileInvalid)
			}
			if rounder.Calls() != 0 {
				t.Fatalf("invalid body ran %d rounds", rounder.Calls())
			}
		})
	}
}

// TestReconcileFailureAnswers verifies method, stopped and round-failure
// answers (KOSD-C-109).
func TestReconcileFailureAnswers(t *testing.T) {
	trigger := triggerJSON(t, ReconcileRequest{
		Group: dock.APIGroup, Resource: dock.EntryResource, Namespace: "apps", Name: "desktop",
	})

	t.Run("method", func(t *testing.T) {
		server := bareServer(&roundRecorder{})
		server.ready.Store(true)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/reconcile", nil))
		if response.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET /reconcile answered %d, want 405", response.Code)
		}
	})

	t.Run("stopping before the round", func(t *testing.T) {
		rounder := &roundRecorder{}
		server := bareServer(rounder)
		server.ready.Store(true)
		server.stopping.Store(true)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/reconcile", strings.NewReader(trigger)))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("stopping trigger answered %d, want 503", response.Code)
		}
		if rounder.Calls() != 0 {
			t.Fatalf("a stopped endpoint ran %d rounds", rounder.Calls())
		}
	})

	t.Run("round failure", func(t *testing.T) {
		rounder := &roundRecorder{err: context.DeadlineExceeded}
		server := bareServer(rounder)
		server.ready.Store(true)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/reconcile", strings.NewReader(trigger)))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("failed round answered %d, want 503", response.Code)
		}
		if code := failureCode(t, response); code != CodeReconcileUnavailable {
			t.Errorf("failed round code = %q, want %q", code, CodeReconcileUnavailable)
		}
		if rounder.Calls() != 1 {
			t.Fatalf("rounds run = %d, want 1", rounder.Calls())
		}
	})
}

// TestReconcileStopsDuringRound verifies a round cut short by stopping or a
// canceled request answers 503 so the kernel may retry (KOSD-C-109).
func TestReconcileStopsDuringRound(t *testing.T) {
	trigger := triggerJSON(t, ReconcileRequest{
		Group: dock.APIGroup, Resource: dock.EntryResource, Namespace: "apps", Name: "desktop",
	})

	t.Run("stopping flag raised during the round", func(t *testing.T) {
		rounder := &roundRecorder{}
		server := bareServer(rounder)
		server.ready.Store(true)
		rounder.onRound = func(context.Context, reconcile.Request) {
			server.stopping.Store(true)
		}
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/reconcile", strings.NewReader(trigger)))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("trigger stopped mid-round answered %d, want 503", response.Code)
		}
		if rounder.Calls() != 1 {
			t.Fatalf("rounds run = %d, want 1", rounder.Calls())
		}
	})

	t.Run("request canceled during the round", func(t *testing.T) {
		rounder := &roundRecorder{}
		server := bareServer(rounder)
		server.ready.Store(true)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		request := httptest.NewRequest(http.MethodPost, "/reconcile", strings.NewReader(trigger)).WithContext(ctx)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("canceled trigger answered %d, want 503", response.Code)
		}
	})
}

// TestReconcileSerializesRounds verifies one controller runs one round at a
// time (KOSD-C-80, KOSD-C-109).
func TestReconcileSerializesRounds(t *testing.T) {
	started := make(chan struct{}, 2)
	gate := make(chan struct{})
	rounder := &roundRecorder{onRound: func(context.Context, reconcile.Request) {
		started <- struct{}{}
		<-gate
	}}
	server := bareServer(rounder)
	server.ready.Store(true)

	first := httptest.NewRecorder()
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		request := httptest.NewRequest(http.MethodPost, "/reconcile",
			strings.NewReader(triggerJSON(t, ReconcileRequest{
				Group: dock.APIGroup, Resource: dock.EntryResource, Namespace: "apps", Name: "one",
			})))
		server.Handler().ServeHTTP(first, request)
	}()
	<-started

	second := httptest.NewRecorder()
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		request := httptest.NewRequest(http.MethodPost, "/reconcile",
			strings.NewReader(triggerJSON(t, ReconcileRequest{
				Group: dock.APIGroup, Resource: dock.EntryResource, Namespace: "apps", Name: "two",
			})))
		server.Handler().ServeHTTP(second, request)
	}()
	select {
	case <-started:
		t.Fatal("a second round started while the first was still in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(gate)
	<-started
	<-firstDone
	<-secondDone
	if first.Code != http.StatusNoContent || second.Code != http.StatusNoContent {
		t.Fatalf("serialized answers = %d and %d, want 204", first.Code, second.Code)
	}
}

// TestNewServerRequiresRunnerAndIdentity verifies the endpoint refuses to
// start without a runner or usable identity material (KOSD-C-109).
func TestNewServerRequiresRunnerAndIdentity(t *testing.T) {
	pki := writeTestPKI(t)
	cfg := ServerConfig{Address: "  ", TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile}

	if _, err := NewServer(cfg, nil, nil); err == nil {
		t.Fatal("NewServer accepted a nil runner")
	}
	server, err := NewServer(cfg, &roundRecorder{}, nil)
	if err != nil {
		t.Fatalf("build the server: %v", err)
	}
	if server.address != DefaultAddress {
		t.Fatalf("server address = %q, want the default %q", server.address, DefaultAddress)
	}
	if server.Ready() {
		t.Fatal("a server that is not serving reported ready")
	}
	if _, err := NewServer(ServerConfig{TLSCert: pki.serverCert, TLSKey: pki.serverKey}, &roundRecorder{}, nil); err == nil {
		t.Fatal("NewServer accepted a missing client CA")
	}
	cfg.Address = ":9443"
	server, err = NewServer(cfg, &roundRecorder{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("build the server on its configured address: %v", err)
	}
	if server.address != ":9443" {
		t.Fatalf("server address = %q, want :9443", server.address)
	}
}

// TestServerTLSConfigRejectsUnusableMaterial verifies the endpoint refuses an
// unusable certificate, key or client CA (KOSD-C-109).
func TestServerTLSConfigRejectsUnusableMaterial(t *testing.T) {
	pki := writeTestPKI(t)
	badFile := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(badFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write the unusable material: %v", err)
	}
	cases := map[string]struct{ cert, key, ca string }{
		"missing certificate": {cert: "", key: pki.serverKey, ca: pki.caFile},
		"missing key":         {cert: pki.serverCert, key: "", ca: pki.caFile},
		"unreadable pair":     {cert: badFile, key: badFile, ca: pki.caFile},
		"missing CA":          {cert: pki.serverCert, key: pki.serverKey, ca: ""},
		"unreadable CA":       {cert: pki.serverCert, key: pki.serverKey, ca: filepath.Join(t.TempDir(), "missing.crt")},
		"unusable CA":         {cert: pki.serverCert, key: pki.serverKey, ca: badFile},
	}
	for name, material := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ServerTLSConfig(material.cert, material.key, material.ca); err == nil {
				t.Fatalf("ServerTLSConfig accepted %s", name)
			}
		})
	}
	config, err := ServerTLSConfig(pki.serverCert, pki.serverKey, pki.caFile)
	if err != nil {
		t.Fatalf("load the test identity: %v", err)
	}
	if config.ClientAuth != tls.RequireAndVerifyClientCert || config.MinVersion != tls.VersionTLS12 {
		t.Fatalf("TLS config = %+v, want required client certificates over TLS 1.2+", config)
	}
}

// waitReady polls readiness after the serving goroutine starts.
func waitReady(t *testing.T, server *Server) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if server.Ready() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the endpoint did not become ready")
}

// TestServeServesMTLSAndStops verifies the private endpoint authenticates the
// kernel's client certificate, serves both routes, and stops cleanly
// (KOSD-C-109, KOSD-C-111).
func TestServeServesMTLSAndStops(t *testing.T) {
	pki := writeTestPKI(t)
	rounder := &roundRecorder{}
	server, err := NewServer(ServerConfig{
		TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile,
	}, rounder, nil)
	if err != nil {
		t.Fatalf("build the server: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.serve(ctx, listener) }()
	waitReady(t, server)

	base := "https://" + listener.Addr().String()
	client := pki.mtlsClient(t)
	response, err := client.Get(base + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("GET /readyz = %d, want 204", response.StatusCode)
	}

	body := triggerJSON(t, ReconcileRequest{
		Group: dock.APIGroup, Resource: dock.EntryResource, Namespace: "apps", Name: "desktop",
	})
	response, err = client.Post(base+"/reconcile", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /reconcile: %v", err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("POST /reconcile = %d, want 204", response.StatusCode)
	}
	requests := rounder.Requests()
	if len(requests) != 1 || requests[0] != (reconcile.Request{
		Kind: dock.EntryKind, Namespace: "apps", Name: "desktop",
	}) {
		t.Fatalf("rounds run = %+v, want the triggered entry", requests)
	}

	untrusted := newHTTPClient(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pki.caPool(t)})
	if response, err := untrusted.Get(base + "/readyz"); err == nil {
		response.Body.Close()
		t.Fatal("the endpoint accepted a peer without a trusted client certificate")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("stop the endpoint: %v", err)
	}
	if server.Ready() {
		t.Fatal("the endpoint reported ready after stopping")
	}
}

// TestServeReportsListenerFailure verifies a serving failure is returned and
// readiness clears.
func TestServeReportsListenerFailure(t *testing.T) {
	pki := writeTestPKI(t)
	server, err := NewServer(ServerConfig{
		TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile,
	}, &roundRecorder{}, nil)
	if err != nil {
		t.Fatalf("build the server: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	listener.Close()
	if err := server.serve(context.Background(), listener); err == nil {
		t.Fatal("serve returned nil on a closed listener")
	}
	if server.Ready() {
		t.Fatal("the endpoint reported ready after a serving failure")
	}
}

// TestRunRejectsAnUnusableAddress verifies Run reports a listen failure.
func TestRunRejectsAnUnusableAddress(t *testing.T) {
	pki := writeTestPKI(t)
	server, err := NewServer(ServerConfig{
		Address: "invalid address", TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile,
	}, &roundRecorder{}, nil)
	if err != nil {
		t.Fatalf("build the server: %v", err)
	}
	if err := server.Run(context.Background()); err == nil {
		t.Fatal("Run accepted an unusable listen address")
	}
}

// TestRunServesAndStops verifies Run opens its configured address, answers
// readiness, and returns once the context is canceled (KOSD-C-109, KOSD-C-111).
func TestRunServesAndStops(t *testing.T) {
	pki := writeTestPKI(t)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe a free port: %v", err)
	}
	address := probe.Addr().String()
	probe.Close()

	server, err := NewServer(ServerConfig{
		Address: address, TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile,
	}, &roundRecorder{}, nil)
	if err != nil {
		t.Fatalf("build the server: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.Run(ctx) }()

	client := pki.mtlsClient(t)
	deadline := time.Now().Add(3 * time.Second)
	ready := false
	var lastErr error
	for time.Now().Before(deadline) {
		response, err := client.Get("https://" + address + "/readyz")
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusNoContent {
				ready = true
				break
			}
			lastErr = nil
		} else {
			lastErr = err
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ready {
		cancel()
		<-errCh
		t.Fatalf("the endpoint did not answer readiness: %v", lastErr)
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("stop the endpoint: %v", err)
	}
}
