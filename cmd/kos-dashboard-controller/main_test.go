package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/backend"
)

// writeTestIdentity writes one self-signed CA certificate and its key; the
// same certificate serves as the serving identity and the client CA bundle,
// so a test can get past TLS loading to the wiring it exercises.
func writeTestIdentity(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the test key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "controller-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create the test certificate: %v", err)
	}
	encodedKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("encode the test key: %v", err)
	}
	dir := t.TempDir()
	certFile = filepath.Join(dir, "tls.crt")
	keyFile = filepath.Join(dir, "tls.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write the certificate: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encodedKey}), 0o600); err != nil {
		t.Fatalf("write the key: %v", err)
	}
	return certFile, keyFile
}

// writeKubeconfig writes a minimal kubeconfig the native client can parse
// without dialing anything.
func writeKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	content := `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
users:
- name: test
  user: {}
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write the kubeconfig: %v", err)
	}
	return path
}

// serveRecorder records whether the serving branch was reached.
type serveRecorder struct {
	started bool
}

func (r *serveRecorder) serve(context.Context, *backend.Server) error {
	r.started = true
	return nil
}

// TestRunWithAcceptsTheLauncherFlags verifies the command accepts every flag
// the installation passes to a controller backend and reaches the serving
// branch (KOSD-C-106, KOSD-C-109).
func TestRunWithAcceptsTheLauncherFlags(t *testing.T) {
	certFile, keyFile := writeTestIdentity(t)
	kubeconfig := writeKubeconfig(t)
	args := []string{
		"-address", "127.0.0.1:0",
		"-tls-cert", certFile,
		"-tls-key", keyFile,
		"-client-ca", certFile,
		"-control-plane-url", "https://kos-control-plane.kos-system.svc:9445",
		"-control-plane-ca", certFile,
		"-kubeconfig", kubeconfig,
	}
	recorder := &serveRecorder{}
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&output, nil))
	if code := runWith(context.Background(), args, &output, logger, recorder.serve); code != 0 {
		t.Fatalf("runWith exited %d, want 0; output: %s", code, output.String())
	}
	if !recorder.started {
		t.Fatal("runWith did not reach the serving branch")
	}
}

// TestRunWithRejectsUnusableInvocation verifies help and malformed flag
// invocations return the flag-package codes and an unusable configuration
// fails before serving.
func TestRunWithRejectsUnusableInvocation(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	if code := runWith(context.Background(), []string{"-h"}, io.Discard, logger,
		func(context.Context, *backend.Server) error { return nil }); code != 0 {
		t.Fatalf("-h exited %d, want 0", code)
	}
	if code := runWith(context.Background(), []string{"-no-such-flag"}, io.Discard, logger,
		func(context.Context, *backend.Server) error { return nil }); code != 2 {
		t.Fatalf("an unknown flag exited %d, want 2", code)
	}
	recorder := &serveRecorder{}
	if code := runWith(context.Background(), []string{"-kubeconfig", writeKubeconfig(t)}, io.Discard, logger,
		recorder.serve); code != 1 {
		t.Fatalf("a configuration without TLS exited %d, want 1", code)
	}
	if recorder.started {
		t.Fatal("an unusable configuration reached the serving branch")
	}
}

// TestRunWithReportsServingFailure verifies a serving failure returns 1.
func TestRunWithReportsServingFailure(t *testing.T) {
	certFile, keyFile := writeTestIdentity(t)
	args := []string{
		"-tls-cert", certFile,
		"-tls-key", keyFile,
		"-client-ca", certFile,
		"-kubeconfig", writeKubeconfig(t),
	}
	started := false
	code := runWith(context.Background(), args, io.Discard, slog.New(slog.DiscardHandler),
		func(context.Context, *backend.Server) error {
			started = true
			return errors.New("serve failed")
		})
	if code != 1 {
		t.Fatalf("a serving failure exited %d, want 1", code)
	}
	if !started {
		t.Fatal("the serving branch was not reached")
	}
}
