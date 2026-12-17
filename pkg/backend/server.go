// Package backend is the desktop entry controller's independent backend
// (KOSD-C-106, KOSD-C-109). It serves the installation's private reconcile
// trigger over mTLS and writes DesktopEntry objects natively with the backend's
// own identity (KOSD-C-107).
package backend

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/pkg/reconcile"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// Stable reconcile failure codes; the private trigger endpoint's own failures.
const (
	CodeReconcileForbidden   = "reconcile_forbidden"
	CodeReconcileInvalid     = "reconcile_request_invalid"
	CodeReconcileUnavailable = "reconcile_unavailable"
	CodeReconcileMethod      = "reconcile_method_not_allowed"

	CodeInventoryInvalid     = "inventory_request_invalid"
	CodeInventoryUnavailable = "inventory_unavailable"
	CodeInventoryMethod      = "inventory_method_not_allowed"
)

// DefaultAddress is the private HTTPS service's default port (KOSD-C-109).
const DefaultAddress = ":8443"

// applicationResource is the served resource name of the kernel application
// class the controller observes (KOSD-C-78, KOSD-C-79).
const applicationResource = "applications"

// ReconcileRequest is the trigger body KOSD-C-109 fixes: the object identity
// only, with the core group and cluster scope as empty strings.
type ReconcileRequest struct {
	Group     string `json:"group"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// RoundRunner runs one reconcile round for the identity the trigger names
// (KOSD-C-06).
type RoundRunner interface {
	Reconcile(ctx context.Context, request reconcile.Request) error
}

// ControllerRunner adapts the desktop entry lifecycle controller to the
// backend's round interface.
type ControllerRunner struct {
	Controller *dock.Controller
}

// Reconcile runs one round of the entry controller.
func (r ControllerRunner) Reconcile(ctx context.Context, request reconcile.Request) error {
	_, err := r.Controller.Reconcile(ctx, request)
	return err
}

// Inventory runs one KOSD-C-128 inventory round for the trusted entry.
func (r ControllerRunner) Inventory(ctx context.Context, request dock.InventoryRequest) dock.InventoryResponse {
	return r.Controller.Inventory(ctx, request)
}

// InventoryRunner runs one KOSD-C-128 inventory round over the private
// endpoint. A runner that does not implement it leaves the endpoint
// unavailable rather than answering an empty inventory.
type InventoryRunner interface {
	Inventory(ctx context.Context, request dock.InventoryRequest) dock.InventoryResponse
}

// ServerConfig is the private endpoint's serving configuration.
type ServerConfig struct {
	// Address is the listen address; empty uses DefaultAddress.
	Address string
	// TLSCert and TLSKey are the backend's serving identity, which the
	// installation also issues for the kernel's client verification.
	TLSCert string
	TLSKey  string
	// ClientCA is the CA that signs the kernel's client certificate
	// (KOSD-C-109).
	ClientCA string
}

// Server is the private reconcile endpoint. It holds the round serialization,
// the readiness evidence and the stopped flag; it serves no business reads or
// writes beyond the entries the controller owns.
type Server struct {
	address   string
	tlsConfig *tls.Config
	runner    RoundRunner
	inventory InventoryRunner
	log       *slog.Logger

	ready    atomic.Bool
	stopping atomic.Bool
	rounds   sync.Mutex
	handler  http.Handler
}

// NewServer builds the private endpoint. It loads the serving identity and the
// kernel's client CA; a missing or unusable item is an error, so a server that
// cannot authenticate the installation never starts (KOSD-C-109).
func NewServer(cfg ServerConfig, runner RoundRunner, logger *slog.Logger) (*Server, error) {
	if runner == nil {
		return nil, fmt.Errorf("kos-dashboard controller backend: no round runner")
	}
	address := strings.TrimSpace(cfg.Address)
	if address == "" {
		address = DefaultAddress
	}
	tlsConfig, err := ServerTLSConfig(cfg.TLSCert, cfg.TLSKey, cfg.ClientCA)
	if err != nil {
		return nil, err
	}
	server := &Server{
		address:   address,
		tlsConfig: tlsConfig,
		runner:    runner,
		log:       loggerOf(logger),
	}
	if inventory, ok := runner.(InventoryRunner); ok {
		server.inventory = inventory
	}
	server.handler = server.routes()
	return server, nil
}

// ServerTLSConfig loads the backend's serving identity and requires a client
// certificate signed by clientCAFile. A peer without a trusted certificate is
// rejected during the handshake (KOSD-C-109).
func ServerTLSConfig(certFile, keyFile, clientCAFile string) (*tls.Config, error) {
	if strings.TrimSpace(certFile) == "" || strings.TrimSpace(keyFile) == "" {
		return nil, fmt.Errorf("kos-dashboard controller backend: the TLS certificate and key are required")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("kos-dashboard controller backend: load the TLS identity: %w", err)
	}
	pool, err := caPool(clientCAFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{pair},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}, nil
}

// caPool reads one PEM CA bundle.
func caPool(file string) (*x509.CertPool, error) {
	if strings.TrimSpace(file) == "" {
		return nil, fmt.Errorf("kos-dashboard controller backend: a CA bundle is required")
	}
	encoded, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("kos-dashboard controller backend: read the CA bundle %s: %w", file, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(encoded) {
		return nil, fmt.Errorf("kos-dashboard controller backend: the CA bundle %s holds no certificate", file)
	}
	return pool, nil
}

// Run serves the private endpoint until ctx is canceled (KOSD-C-109).
func (s *Server) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.address)
	if err != nil {
		return fmt.Errorf("kos-dashboard controller backend: listen on %s: %w", s.address, err)
	}
	return s.serve(ctx, listener)
}

// serve runs the HTTPS server on an already-bound listener and, on ctx
// cancellation, stops accepting rounds and waits for the in-flight round to
// finish (KOSD-C-111).
func (s *Server) serve(ctx context.Context, listener net.Listener) error {
	httpServer := &http.Server{
		Handler:           s.handler,
		TLSConfig:         s.tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.ready.Store(true)
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.ServeTLS(listener, "", "")
	}()
	select {
	case <-ctx.Done():
		s.ready.Store(false)
		s.stopping.Store(true)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		shutdownErr := httpServer.Shutdown(shutdownCtx)
		serveErr := <-errCh
		if shutdownErr != nil {
			return fmt.Errorf("kos-dashboard controller backend: stop the private endpoint: %w", shutdownErr)
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			return serveErr
		}
		return nil
	case err := <-errCh:
		s.ready.Store(false)
		if err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	}
}

// Ready reports whether the endpoint is configured and accepting rounds.
func (s *Server) Ready() bool { return s.readyForRounds() }

// Handler returns the private HTTP handler; the transport supplies the mTLS
// peer authentication.
func (s *Server) Handler() http.Handler { return s.handler }

// routes builds the private endpoints: reconcile triggers, readiness and the
// KOSD-C-128 inventory query.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", s.handleReadyz)
	mux.HandleFunc("/reconcile", s.handleReconcile)
	mux.HandleFunc(dock.InventoryPath, s.handleInventory)
	return mux
}

// handleReadyz reports readiness without a business write (KOSD-C-109).
func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFailure(w, http.StatusMethodNotAllowed, CodeReconcileMethod, "就绪检查只接受 GET")
		return
	}
	if !s.readyForRounds() {
		writeFailure(w, http.StatusServiceUnavailable, CodeReconcileUnavailable, "后端当前不接受投递轮次")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleReconcile accepts one trigger, rejects an out-of-scope target, and runs
// one round serially (KOSD-C-109).
func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFailure(w, http.StatusMethodNotAllowed, CodeReconcileMethod, "调和触发只接受 POST")
		return
	}
	if s.stopping.Load() {
		writeFailure(w, http.StatusServiceUnavailable, CodeReconcileUnavailable, "后端正在停止")
		return
	}
	trigger, err := decodeReconcile(r.Body)
	if err != nil {
		writeFailure(w, http.StatusBadRequest, CodeReconcileInvalid, err.Error())
		return
	}
	target, inScope := targetOf(trigger)
	if !inScope {
		writeFailure(w, http.StatusForbidden, CodeReconcileForbidden,
			fmt.Sprintf("资源 %s/%s 不在条目控制器的范围内", trigger.Group, trigger.Resource))
		return
	}
	if strings.TrimSpace(trigger.Namespace) == "" {
		writeFailure(w, http.StatusBadRequest, CodeReconcileInvalid, "调和触发缺少 namespace")
		return
	}
	s.rounds.Lock()
	defer s.rounds.Unlock()
	if s.stopping.Load() {
		writeFailure(w, http.StatusServiceUnavailable, CodeReconcileUnavailable, "后端正在停止")
		return
	}
	if err := s.runner.Reconcile(r.Context(), target); err != nil {
		s.log.Warn("desktop entry round failed", "error", err)
		writeFailure(w, http.StatusServiceUnavailable, CodeReconcileUnavailable, "调和轮次未完成，可以重试")
		return
	}
	if s.stopping.Load() || r.Context().Err() != nil {
		writeFailure(w, http.StatusServiceUnavailable, CodeReconcileUnavailable, "调和轮次随停止结束，可以重试")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// targetOf maps one trigger's class to the reconcile request the controller
// understands; anything outside the managed entry class and the observed kernel
// application class is out of scope.
func targetOf(trigger ReconcileRequest) (reconcile.Request, bool) {
	switch {
	case trigger.Group == dock.APIGroup && trigger.Resource == dock.EntryResource:
		return reconcile.Request{Kind: dock.EntryKind, Namespace: trigger.Namespace, Name: trigger.Name}, true
	case trigger.Group == api.Group && trigger.Resource == applicationResource:
		return reconcile.Request{Kind: dock.ApplicationKind, Namespace: trigger.Namespace, Name: trigger.Name}, true
	default:
		return reconcile.Request{}, false
	}
}

// decodeReconcile reads one exact trigger body.
func decodeReconcile(body io.Reader) (ReconcileRequest, error) {
	request := ReconcileRequest{}
	decoder := json.NewDecoder(io.LimitReader(body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return ReconcileRequest{}, fmt.Errorf("调和触发的 JSON 无法读取：%v", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ReconcileRequest{}, fmt.Errorf("调和触发带有多余内容")
	}
	if strings.TrimSpace(request.Resource) == "" || strings.TrimSpace(request.Name) == "" {
		return ReconcileRequest{}, fmt.Errorf("调和触发缺少 resource 或 name")
	}
	return request, nil
}

// readyForRounds reports whether the endpoint is ready: serving and not
// stopping.
func (s *Server) readyForRounds() bool {
	return s.ready.Load() && !s.stopping.Load()
}

// writeFailure answers with the stable code and no object content.
func writeFailure(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{Code: code, Message: message})
}

// loggerOf returns the logger, or a discarding one.
func loggerOf(logger *slog.Logger) *slog.Logger {
	if logger != nil {
		return logger
	}
	return slog.New(slog.DiscardHandler)
}
