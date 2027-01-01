package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/pkg/bff"
)

const testAssetServiceDNS = "kos-dashboard-assets.kos-system.svc.cluster.local"

type assetTestCA struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

func newAssetTestCA(t *testing.T) *assetTestCA {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kos-dashboard-assets-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create the CA certificate: %v", err)
	}
	caCertificate, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse the CA certificate: %v", err)
	}
	return &assetTestCA{certificate: caCertificate, key: caKey}
}

// writeAssetTLSDirectory writes the install-delivered tls.crt, tls.key and ca.crt
// the internal asset listener terminates TLS with (ADM-C-77, KOSD-C-130).
func writeAssetTLSDirectory(t *testing.T, directory string, ca *assetTestCA, serial int64, dnsNames []string) {
	t.Helper()
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: testAssetServiceDNS},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     dnsNames,
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, ca.certificate, &leafKey.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("create the leaf certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("encode the leaf key: %v", err)
	}
	write := func(name, blockType string, der []byte) {
		t.Helper()
		encoded := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
		if err := os.WriteFile(filepath.Join(directory, name), encoded, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	write("ca.crt", "CERTIFICATE", ca.certificate.Raw)
	write("tls.crt", "CERTIFICATE", leafDER)
	write("tls.key", "EC PRIVATE KEY", keyDER)
}

func assetTLSDirectory(t *testing.T) (string, *assetTestCA) {
	t.Helper()
	directory := t.TempDir()
	ca := newAssetTestCA(t)
	writeAssetTLSDirectory(t, directory, ca, 2, []string{testAssetServiceDNS, "localhost"})
	return directory, ca
}

// enabledAssetOptions is a complete configuration for the internal asset
// listener, including the certificate directory it requires.
func enabledAssetOptions() options {
	config := validOptions()
	config.assetAddress = ":8443"
	config.assetTLSDir = "/run/kos-dashboard/assets-tls"
	return config
}

// listenerServer builds a front with one actually loaded application binding,
// which is what the private readiness probe requires (KOSD-C-130).
func listenerServer(t *testing.T, config options) *bff.Server {
	t.Helper()
	manifest, err := json.Marshal(map[string]any{
		"id": "files", "name": "Files", "version": "2.0.0",
		"icon":  "https://files.apps.example.test/icon.svg",
		"entry": "https://files.apps.example.test/index.html",
		"window": map[string]any{
			"width": 800, "height": 600, "minWidth": 320, "minHeight": 240,
			"resizable": true, "mode": "single", "defaultState": "normal",
		},
		"permissions": []string{},
	})
	if err != nil {
		t.Fatalf("encode the application manifest: %v", err)
	}
	upstream, err := url.Parse(config.upstream)
	if err != nil {
		t.Fatalf("parse the upstream: %v", err)
	}
	server, err := bff.New(bff.Config{
		Upstream:        upstream,
		ConsoleOrigin:   config.consoleOrigin,
		FrameOrigins:    config.frameOrigins,
		Apps:            apphost.MemorySource{{Extension: "files-ext", Component: "files", Phase: apphost.PhaseReady, Digest: "sha256:aaaa", Manifest: manifest}},
		AssetFiles:      &apphost.DirAssets{Root: config.appAssetsRoot},
		AssetTLSDir:     config.assetTLSDir,
		AssetServiceDNS: config.assetServiceDNS,
	})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	return server
}

func assetTLSRoots(t *testing.T, ca *assetTestCA) *x509.CertPool {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(ca.certificate)
	return roots
}

// TestAssetListenerOptions__DefaultDisabled checks the internal listener stays
// off unless an operator names its address, so local runs need no certificate.
func TestAssetListenerOptions__DefaultDisabled(t *testing.T) {
	parsed, err := parseOptions(nil)
	if err != nil {
		t.Fatalf("parse the options: %v", err)
	}
	if parsed.assetAddress != "" {
		t.Fatalf("asset address = %q, want disabled by default", parsed.assetAddress)
	}
	if parsed.assetTLSDir != "" || parsed.assetServiceDNS != "" || parsed.appOriginsFile != "" {
		t.Fatalf("internal listener paths = %q/%q/%q, want no defaults when disabled",
			parsed.assetTLSDir, parsed.assetServiceDNS, parsed.appOriginsFile)
	}
	enabled, err := parseOptions([]string{"-asset-address=:8443"})
	if err != nil {
		t.Fatalf("parse the enabled options: %v", err)
	}
	if enabled.assetTLSDir != "/run/kos-dashboard/assets-tls" ||
		enabled.assetServiceDNS != testAssetServiceDNS ||
		enabled.appOriginsFile != defaultAppOriginsFile {
		t.Fatalf("enabled defaults = %q/%q/%q, want the install paths",
			enabled.assetTLSDir, enabled.assetServiceDNS, enabled.appOriginsFile)
	}
}

// TestValidate__RequiresAssetTLSDir checks an enabled internal listener refuses
// to start without the install-delivered certificate directory (KOSD-C-130).
func TestValidate__RequiresAssetTLSDir(t *testing.T) {
	config := enabledAssetOptions()
	if err := config.validate(); err != nil {
		t.Fatalf("complete enabled configuration rejected: %v", err)
	}
	config.assetTLSDir = ""
	err := config.validate()
	if err == nil {
		t.Fatal("the process started with an internal asset address but no certificate directory")
	}
	if !strings.Contains(err.Error(), "-asset-tls-dir") {
		t.Fatalf("error = %q, want it to name -asset-tls-dir", err)
	}
}

// TestValidate__RequiresAssetServiceDNS checks the enabled listener names the
// fixed Service DNS name its certificate must cover (KOSD-C-130).
func TestValidate__RequiresAssetServiceDNS(t *testing.T) {
	config := enabledAssetOptions()
	if err := config.validate(); err != nil {
		t.Fatalf("complete enabled configuration rejected: %v", err)
	}
	config.assetServiceDNS = ""
	err := config.validate()
	if err == nil {
		t.Fatal("the process started with an internal asset address but no Service DNS name")
	}
	if !strings.Contains(err.Error(), "-asset-service-dns") {
		t.Fatalf("error = %q, want it to name -asset-service-dns", err)
	}
}

// TestValidate__RequiresAppOriginsFile checks the enabled internal listener
// names the mounted origin claim registry so bindings do not wait for a user
// session (KOSD-C-130).
func TestValidate__RequiresAppOriginsFile(t *testing.T) {
	config := enabledAssetOptions()
	if err := config.validate(); err != nil {
		t.Fatalf("complete enabled configuration rejected: %v", err)
	}
	config.appOriginsFile = ""
	err := config.validate()
	if err == nil {
		t.Fatal("the process started with an internal asset address but no origin claim registry")
	}
	if !strings.Contains(err.Error(), "-app-origins-file") {
		t.Fatalf("error = %q, want it to name -app-origins-file", err)
	}
}

// TestAssetListener__ServesPrivateReadyProbeOverTLS checks the internal HTTPS
// listener answers the private readiness probe with an empty 204, refuses other
// paths, and the public listener never exposes that route (KOSD-C-130,
// DASH-C-76).
func TestAssetListener__ServesPrivateReadyProbeOverTLS(t *testing.T) {
	certDir, ca := assetTLSDirectory(t)
	config := validOptions()
	config.appAssetsRoot = t.TempDir()
	config.assetAddress = "127.0.0.1:0"
	config.assetTLSDir = certDir
	config.frameOrigins = []string{"https://files.apps.example.test"}
	server := listenerServer(t, config)

	bound, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind the asset listener: %v", err)
	}
	assetListener := newAssetListener(config, server)
	go func() {
		_ = assetListener.ServeTLS(bound, "", "")
	}()
	t.Cleanup(func() { _ = assetListener.Close() })

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs:    assetTLSRoots(t, ca),
		ServerName: testAssetServiceDNS,
	}}}
	base := "https://" + bound.Addr().String()

	response, err := client.Get(base + "/internal/app-assets/ready")
	if err != nil {
		t.Fatalf("probe the internal asset listener: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent || len(body) != 0 {
		t.Fatalf("private probe = %d %q, want an empty %d", response.StatusCode, body, http.StatusNoContent)
	}

	response, err = client.Get(base + "/healthz")
	if err != nil {
		t.Fatalf("read a non-asset path on the internal listener: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("internal /healthz = %d, want %d", response.StatusCode, http.StatusNotFound)
	}

	publicRequest := httptest.NewRequest(http.MethodGet, "/internal/app-assets/ready", nil)
	publicResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(publicResponse, publicRequest)
	if publicResponse.Code != http.StatusNotFound {
		t.Fatalf("public readiness route = %d, want %d", publicResponse.Code, http.StatusNotFound)
	}
}

// TestAssetListener__TLSAndReadinessShareRotatedMaterial checks the TLS
// handshake certificate and the empty-body readiness probe observe the same
// loaded material before and after rotation, and a same-CA certificate with a
// wrong Service DNS name fails both (KOSD-C-130, ADM-C-77).
func TestAssetListener__TLSAndReadinessShareRotatedMaterial(t *testing.T) {
	certDir, ca := assetTLSDirectory(t)
	config := validOptions()
	config.appAssetsRoot = t.TempDir()
	config.assetAddress = "127.0.0.1:0"
	config.assetTLSDir = certDir
	config.frameOrigins = []string{"https://files.apps.example.test"}
	server := listenerServer(t, config)

	bound, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind the asset listener: %v", err)
	}
	assetListener := newAssetListener(config, server)
	go func() {
		_ = assetListener.ServeTLS(bound, "", "")
	}()
	t.Cleanup(func() { _ = assetListener.Close() })
	base := "https://" + bound.Addr().String()

	var observed int64
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			RootCAs:    assetTLSRoots(t, ca),
			ServerName: testAssetServiceDNS,
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) > 0 {
					observed = state.PeerCertificates[0].SerialNumber.Int64()
				}
				return nil
			},
		},
	}}
	probe := func(t *testing.T) {
		t.Helper()
		response, err := client.Get(base + "/internal/app-assets/ready")
		if err != nil {
			t.Fatalf("probe the rotated internal asset listener: %v", err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusNoContent || len(body) != 0 {
			t.Fatalf("private probe = %d %q, want empty %d", response.StatusCode, body, http.StatusNoContent)
		}
	}

	probe(t)
	if observed != 2 {
		t.Fatalf("handshake certificate serial = %d before rotation, want 2", observed)
	}

	writeAssetTLSDirectory(t, certDir, ca, 3, []string{testAssetServiceDNS})
	probe(t)
	if observed != 3 {
		t.Fatalf("handshake certificate serial = %d after rotation, want 3", observed)
	}

	writeAssetTLSDirectory(t, certDir, ca, 4, []string{"other.kos-system.svc.cluster.local"})
	direct := httptest.NewRecorder()
	server.InternalHandler().ServeHTTP(direct, httptest.NewRequest(http.MethodGet, "/internal/app-assets/ready", nil))
	if direct.Code != http.StatusServiceUnavailable || direct.Body.Len() != 0 {
		t.Fatalf("private probe with wrong Service DNS = %d %q, want empty %d", direct.Code, direct.Body.String(), http.StatusServiceUnavailable)
	}
	if response, err := client.Get(base + "/internal/app-assets/ready"); err == nil {
		_ = response.Body.Close()
		t.Fatalf("handshake accepted a certificate without the fixed Service DNS name: %d", response.StatusCode)
	}
}

// TestAssetListener__MissingServerCAAnswersEmpty503OverVerifiedTLS checks a
// missing BFF readback CA leaves the server handshake intact for a client that
// verifies the certificate and Service DNS, so the private readiness probe can
// still answer its required empty 503 and recover to empty 204.
func TestAssetListener__MissingServerCAAnswersEmpty503OverVerifiedTLS(t *testing.T) {
	certDir, ca := assetTLSDirectory(t)
	config := validOptions()
	config.appAssetsRoot = t.TempDir()
	config.assetAddress = "127.0.0.1:0"
	config.assetTLSDir = certDir
	config.frameOrigins = []string{"https://files.apps.example.test"}
	server := listenerServer(t, config)

	bound, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind the asset listener: %v", err)
	}
	assetListener := newAssetListener(config, server)
	go func() {
		_ = assetListener.ServeTLS(bound, "", "")
	}()
	t.Cleanup(func() { _ = assetListener.Close() })

	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			RootCAs:    assetTLSRoots(t, ca),
			ServerName: testAssetServiceDNS,
		},
	}}
	base := "https://" + bound.Addr().String()
	probe := func(t *testing.T, want int) {
		t.Helper()
		response, err := client.Get(base + "/internal/app-assets/ready")
		if err != nil {
			t.Fatalf("verified HTTPS probe: %v", err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != want || len(body) != 0 {
			t.Fatalf("private probe = %d %q, want empty %d", response.StatusCode, body, want)
		}
	}
	probe(t, http.StatusNoContent)

	caPath := filepath.Join(certDir, "ca.crt")
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatalf("read the BFF CA: %v", err)
	}
	if err := os.Remove(caPath); err != nil {
		t.Fatalf("remove the BFF CA: %v", err)
	}
	probe(t, http.StatusServiceUnavailable)

	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatalf("restore the BFF CA: %v", err)
	}
	probe(t, http.StatusNoContent)
}
