package bff

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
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
	write("tls.crt", "CERTIFICATE", leafDER)
	write("tls.key", "EC PRIVATE KEY", keyDER)
	write("ca.crt", "CERTIFICATE", ca.certificate.Raw)
}

func assetTLSDirectory(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	writeAssetTLSDirectory(t, directory, newAssetTestCA(t), 2, []string{testAssetServiceDNS, "localhost"})
	return directory
}

// readyServer builds a front whose four local readiness preconditions hold,
// leaving the caller to break one of them.
func readyServer(t *testing.T, configure func(*Config)) *Server {
	t.Helper()
	config := Config{
		Upstream:        &url.URL{Scheme: "http", Host: "control.example.test"},
		ConsoleOrigin:   "https://console.example.test",
		FrameOrigins:    []string{"https://files.apps.example.test"},
		Apps:            apphost.MemorySource(assetContributions()),
		AssetFiles:      &apphost.DirAssets{Root: t.TempDir()},
		AssetTLSDir:     assetTLSDirectory(t),
		AssetServiceDNS: testAssetServiceDNS,
	}
	if configure != nil {
		configure(&config)
	}
	server, err := New(config)
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	return server
}

// probeAssetReady calls the private readiness route on one handler.
func probeAssetReady(handler http.Handler) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, "/internal/app-assets/ready", nil)
	request.Host = "kos-dashboard-assets.kos-system.svc.cluster.local"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

// TestAssetReadyAnswersEmpty204WhenAllLocalPreconditionsHold checks the private
// probe answers an empty 204 only from the local checks, and that the public
// listener never exposes it or the internal asset subtree (KOSD-C-130,
// DASH-C-76).
func TestAssetReadyAnswersEmpty204WhenAllLocalPreconditionsHold(t *testing.T) {
	server := readyServer(t, nil)

	ready := probeAssetReady(server.InternalHandler())
	if ready.Code != http.StatusNoContent {
		t.Fatalf("private probe = %d %q, want %d when all four preconditions hold", ready.Code, ready.Body.String(), http.StatusNoContent)
	}
	if ready.Body.Len() != 0 {
		t.Fatalf("private probe body = %q, want empty", ready.Body.String())
	}
	if cache := ready.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("private probe Cache-Control = %q, want no-store", cache)
	}

	public := server.Handler()
	for _, requestPath := range []string{"/internal/app-assets/ready", "/app-assets", "/app-assets/files-ext/files/index.html"} {
		request := httptest.NewRequest(http.MethodGet, requestPath, nil)
		response := httptest.NewRecorder()
		public.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatalf("public %s = %d %q, want %d", requestPath, response.Code, response.Body.String(), http.StatusNotFound)
		}
		if strings.Contains(response.Body.String(), "<html") {
			t.Fatalf("public %s answered the shell: %q", requestPath, response.Body.String())
		}
	}
}

// TestAssetReadyAnswersEmpty503ForEachMissingPrecondition checks every failed
// local precondition answers the private probe with an empty 503 (KOSD-C-130,
// KOSD-TC-238).
func TestAssetReadyAnswersEmpty503ForEachMissingPrecondition(t *testing.T) {
	cases := []struct {
		name      string
		configure func(*testing.T, *Config)
	}{
		{
			name: "asset root is missing",
			configure: func(t *testing.T, config *Config) {
				config.AssetFiles = &apphost.DirAssets{Root: filepath.Join(t.TempDir(), "gone")}
			},
		},
		{
			name: "asset root is a file",
			configure: func(t *testing.T, config *Config) {
				root := filepath.Join(t.TempDir(), "asset-root")
				if err := os.WriteFile(root, []byte("not a directory"), 0o600); err != nil {
					t.Fatalf("write the asset root file: %v", err)
				}
				config.AssetFiles = &apphost.DirAssets{Root: root}
			},
		},
		{
			name: "asset store carries no readable index",
			configure: func(t *testing.T, config *Config) {
				config.AssetFiles = nil
			},
		},
		{
			name: "verification policy is unloaded",
			configure: func(t *testing.T, config *Config) {
				config.ConsoleOrigin = ""
			},
		},
		{
			name: "trust directory is unset",
			configure: func(t *testing.T, config *Config) {
				config.AssetTLSDir = ""
			},
		},
		{
			name: "private key is missing",
			configure: func(t *testing.T, config *Config) {
				if err := os.Remove(filepath.Join(config.AssetTLSDir, "tls.key")); err != nil {
					t.Fatalf("remove tls.key: %v", err)
				}
			},
		},
		{
			name: "ca.crt carries no certificate",
			configure: func(t *testing.T, config *Config) {
				if err := os.WriteFile(filepath.Join(config.AssetTLSDir, "ca.crt"), []byte("not a certificate"), 0o600); err != nil {
					t.Fatalf("write ca.crt: %v", err)
				}
			},
		},
		{
			name: "ca.crt does not verify tls.crt",
			configure: func(t *testing.T, config *Config) {
				other := assetTLSDirectory(t)
				foreignCA, err := os.ReadFile(filepath.Join(other, "ca.crt"))
				if err != nil {
					t.Fatalf("read the foreign CA: %v", err)
				}
				if err := os.WriteFile(filepath.Join(config.AssetTLSDir, "ca.crt"), foreignCA, 0o600); err != nil {
					t.Fatalf("replace ca.crt: %v", err)
				}
			},
		},
		{
			name: "certificate is outside its validity period",
			configure: func(t *testing.T, config *Config) {
				config.Now = func() time.Time { return time.Now().Add(24 * time.Hour) }
			},
		},
		{
			name: "certificate does not cover the fixed Service DNS name",
			configure: func(t *testing.T, config *Config) {
				directory := t.TempDir()
				writeAssetTLSDirectory(t, directory, newAssetTestCA(t), 3, []string{"other.kos-system.svc.cluster.local"})
				config.AssetTLSDir = directory
			},
		},
		{
			name: "application origin bindings are missing",
			configure: func(t *testing.T, config *Config) {
				config.FrameOrigins = nil
			},
		},
		{
			name: "application origin binding is not an origin",
			configure: func(t *testing.T, config *Config) {
				config.FrameOrigins = []string{"https://files.apps.example.test/a/path"}
			},
		},
		{
			name: "application origin binding shares the console origin",
			configure: func(t *testing.T, config *Config) {
				config.FrameOrigins = []string{"https://console.example.test"}
			},
		},
		{
			name: "application origins are configured but no binding is loaded",
			configure: func(t *testing.T, config *Config) {
				config.Apps = apphost.MemorySource(nil)
			},
		},
		{
			name: "configured application origin has no loaded binding",
			configure: func(t *testing.T, config *Config) {
				config.FrameOrigins = []string{"https://orphan.apps.example.test"}
			},
		},
		{
			name: "no application binding source is loaded",
			configure: func(t *testing.T, config *Config) {
				config.Apps = nil
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := readyServer(t, func(config *Config) { tc.configure(t, config) })
			response := probeAssetReady(server.InternalHandler())
			if response.Code != http.StatusServiceUnavailable {
				t.Fatalf("private probe = %d %q, want %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
			}
			if response.Body.Len() != 0 {
				t.Fatalf("private probe body = %q, want empty", response.Body.String())
			}
		})
	}
}

// TestAssetReadyReadsTrustMaterialOnEveryProbe checks a trust file that
// disappears after startup is answered 503, not hidden behind a one-time check.
func TestAssetReadyReadsTrustMaterialOnEveryProbe(t *testing.T) {
	server := readyServer(t, nil)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe = %d, want %d before rotation", response.Code, http.StatusNoContent)
	}
	if err := os.Remove(filepath.Join(server.assetTLSDir, "tls.crt")); err != nil {
		t.Fatalf("remove tls.crt: %v", err)
	}
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("private probe = %d, want %d after tls.crt disappeared", response.Code, http.StatusServiceUnavailable)
	}
}

// TestInternalAssetHandlerServesSignedAssetsOnly checks the internal listener
// serves the signed asset routes and nothing else: no shell, health, session or
// control-plane route (KOSD-C-130, DASH-C-76).
func TestInternalAssetHandlerServesSignedAssetsOnly(t *testing.T) {
	server := assetServer(t)
	address, reason := server.frameAddress(installedEntry(t))
	if address == "" {
		t.Fatalf("frame address = %q (%s), want a signed address", address, reason)
	}
	internal := server.InternalHandler()

	served := httptest.NewRecorder()
	internal.ServeHTTP(served, requestFor(address, "files.apps.example.test"))
	if served.Code != http.StatusOK || served.Body.String() != "<html>v2</html>" {
		t.Fatalf("internal asset read = %d %q, want the signed asset served", served.Code, served.Body.String())
	}

	for _, requestPath := range []string{"/", "/healthz", "/api/v1/apps", "/app-assets"} {
		request := httptest.NewRequest(http.MethodGet, requestPath, nil)
		response := httptest.NewRecorder()
		internal.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatalf("internal %s = %d %q, want %d", requestPath, response.Code, response.Body.String(), http.StatusNotFound)
		}
		if strings.Contains(response.Body.String(), "<html") {
			t.Fatalf("internal %s answered the shell: %q", requestPath, response.Body.String())
		}
	}
}

// TestAssetOriginIgnoresClientForwardedHost checks a client-supplied forwarding
// header never overrides the public origin an asset request is judged on
// (DASH-C-76).
func TestAssetOriginIgnoresClientForwardedHost(t *testing.T) {
	server := assetServer(t)
	address, reason := server.frameAddress(installedEntry(t))
	if address == "" {
		t.Fatalf("frame address = %q (%s), want a signed address", address, reason)
	}

	spoofedConsole := requestFor(address, "files.apps.example.test")
	spoofedConsole.Header.Set("X-Forwarded-Host", "console.example.test")
	if served := serveAsset(server, spoofedConsole); served.Code != http.StatusOK {
		t.Fatalf("asset with a forwarded console host = %d %q, want the forwarded header ignored",
			served.Code, served.Body.String())
	}

	spoofedApp := requestFor(address, "console.example.test")
	spoofedApp.Header.Set("X-Forwarded-Host", "files.apps.example.test")
	if served := serveAsset(server, spoofedApp); served.Code != http.StatusNotFound {
		t.Fatalf("asset on the console origin with a forwarded app host = %d, want %d",
			served.Code, http.StatusNotFound)
	}
}

// TestAssetOriginMatchesTheLoadedApplicationBinding checks an asset request is
// judged by the public authority of the loaded app-origin binding, not by the
// path identifier alone (DASH-C-76, KOSD-C-130).
func TestAssetOriginMatchesTheLoadedApplicationBinding(t *testing.T) {
	server := assetServer(t)
	address, reason := server.frameAddress(installedEntry(t))
	if address == "" {
		t.Fatalf("frame address = %q (%s), want a signed address", address, reason)
	}

	matched := serveAsset(server, requestFor(address, "files.apps.example.test"))
	if matched.Code != http.StatusOK {
		t.Fatalf("asset on its registered origin = %d %q, want %d", matched.Code, matched.Body.String(), http.StatusOK)
	}
	for _, host := range []string{"notes.apps.example.test", "other.apps.example.test"} {
		served := serveAsset(server, requestFor(address, host))
		if served.Code != http.StatusForbidden {
			t.Fatalf("asset on unbound origin %q = %d %q, want %d", host, served.Code, served.Body.String(), http.StatusForbidden)
		}
	}
	forwarded := requestFor(address, "notes.apps.example.test")
	forwarded.Header.Set("X-Forwarded-Host", "files.apps.example.test")
	if served := serveAsset(server, forwarded); served.Code != http.StatusForbidden {
		t.Fatalf("asset with a forwarded bound host = %d %q, want %d", served.Code, served.Body.String(), http.StatusForbidden)
	}
}

// TestAssetRequestRequiresAnActuallyLoadedBinding checks a valid configured
// origin list cannot substitute for a loaded application binding (DASH-C-76,
// KOSD-C-130).
func TestAssetRequestRequiresAnActuallyLoadedBinding(t *testing.T) {
	bound := assetServer(t)
	address, reason := bound.frameAddress(installedEntry(t))
	if address == "" {
		t.Fatalf("frame address = %q (%s), want a signed address", address, reason)
	}
	unbound, err := New(Config{
		Upstream:      &url.URL{Scheme: "http", Host: "control.example.test"},
		SealKey:       bound.sealKey,
		AssetFiles:    bound.assetFiles,
		ConsoleOrigin: "https://console.example.test",
		FrameOrigins:  []string{"https://files.apps.example.test"},
		Apps:          apphost.MemorySource(nil),
	})
	if err != nil {
		t.Fatalf("build the unbound front: %v", err)
	}
	if served := serveAsset(unbound, requestFor(address, "files.apps.example.test")); served.Code != http.StatusNotFound {
		t.Fatalf("asset without a loaded application binding = %d %q, want %d", served.Code, served.Body.String(), http.StatusNotFound)
	}
}

const activeFilesClaims = `{"https://files.apps.example.test":{"componentUID":"files-component","packageDigest":"sha256:aaaa","appID":"files","state":"active"}}`
const drainingFilesClaims = `{"https://files.apps.example.test":{"componentUID":"files-component","packageDigest":"sha256:aaaa","appID":"files","state":"draining"}}`
const dualOriginClaims = `{"https://files.apps.example.test":{"componentUID":"files-component","packageDigest":"sha256:aaaa","appID":"files","state":"active"},"https://files-backend.example.test":{"componentUID":"files-component","packageDigest":"sha256:aaaa","appID":"files","state":"active"},"https://notes.apps.example.test":{"componentUID":"notes-component","packageDigest":"sha256:bbbb","appID":"notes","state":"active"}}`
const dualOriginNotesOnlyClaims = `{"https://notes.apps.example.test":{"componentUID":"notes-component","packageDigest":"sha256:bbbb","appID":"notes","state":"active"}}`
const dualOriginDrainingClaims = `{"https://files.apps.example.test":{"componentUID":"files-component","packageDigest":"sha256:aaaa","appID":"files","state":"draining"},"https://files-backend.example.test":{"componentUID":"files-component","packageDigest":"sha256:aaaa","appID":"files","state":"draining"},"https://notes.apps.example.test":{"componentUID":"notes-component","packageDigest":"sha256:bbbb","appID":"notes","state":"active"}}`

func writeOriginClaims(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write the origin claims: %v", err)
	}
}

// TestAssetOriginBindingsLoadFromClaimsWithoutUser checks the install-delivered
// origin claim registry supplies startup bindings without a user session, a
// restart keeps them, and withdrawal or draining rejects the old binding while
// the assets remain mounted until the claim is restored (DASH-C-76, KOSD-C-130).
func TestAssetOriginBindingsLoadFromClaimsWithoutUser(t *testing.T) {
	claimsPath := filepath.Join(t.TempDir(), "claims.json")
	writeOriginClaims(t, claimsPath, activeFilesClaims)
	files := apphost.NewMemoryAssets()
	if err := files.Publish("files-ext", "2.0.0", "sha256:aaaa", map[string][]byte{
		"index.html": []byte("<html>v2</html>"),
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	config := Config{
		Upstream:        &url.URL{Scheme: "http", Host: "control.example.test"},
		ConsoleOrigin:   "https://console.example.test",
		FrameOrigins:    []string{"https://files.apps.example.test"},
		AppOriginsFile:  claimsPath,
		AssetFiles:      files,
		AssetTLSDir:     assetTLSDirectory(t),
		AssetServiceDNS: testAssetServiceDNS,
	}
	server, err := New(config)
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	address, reason := server.frameAddress(installedEntry(t))
	if address == "" {
		t.Fatalf("frame address = %q (%s), want a signed address", address, reason)
	}
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe before login = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusOK {
		t.Fatalf("asset before login = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}

	restarted, err := New(config)
	if err != nil {
		t.Fatalf("rebuild the front: %v", err)
	}
	restartedAddress, _ := restarted.frameAddress(installedEntry(t))
	if response := probeAssetReady(restarted.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after restart = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
	if served := serveAsset(restarted, requestFor(restartedAddress, "files.apps.example.test")); served.Code != http.StatusOK {
		t.Fatalf("asset after restart = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}

	writeOriginClaims(t, claimsPath, "{}")
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusServiceUnavailable || response.Body.Len() != 0 {
		t.Fatalf("private probe after withdrawing the claim = %d %q, want empty %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusNotFound {
		t.Fatalf("asset after withdrawing the claim = %d %q, want %d while assets remain mounted", served.Code, served.Body.String(), http.StatusNotFound)
	}
	writeOriginClaims(t, claimsPath, activeFilesClaims)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after restoring the claim = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusOK {
		t.Fatalf("asset after restoring the claim = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}

	writeOriginClaims(t, claimsPath, drainingFilesClaims)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("private probe for a draining claim = %d %q, want %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusNotFound {
		t.Fatalf("asset for a draining claim = %d %q, want %d", served.Code, served.Body.String(), http.StatusNotFound)
	}
	writeOriginClaims(t, claimsPath, activeFilesClaims)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after reviving the claim = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
}

// TestAssetOriginBindingsAllowMultipleActiveOriginsPerApp checks an app with
// its own HTTP backend can hold both its entry and backend.health active
// origins without clearing the whole binding table, while another app remains
// ready and asset requests stay limited to the claimed origins (KOSD-C-130,
// KOSD-TC-237, DASH-C-76).
func TestAssetOriginBindingsAllowMultipleActiveOriginsPerApp(t *testing.T) {
	claimsPath := filepath.Join(t.TempDir(), "claims.json")
	writeOriginClaims(t, claimsPath, dualOriginClaims)
	files := apphost.NewMemoryAssets()
	if err := files.Publish("files-ext", "2.0.0", "sha256:aaaa", map[string][]byte{
		"index.html": []byte("<html>v2</html>"),
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	server, err := New(Config{
		Upstream:      &url.URL{Scheme: "http", Host: "control.example.test"},
		ConsoleOrigin: "https://console.example.test",
		FrameOrigins: []string{
			"https://files.apps.example.test",
			"https://files-backend.example.test",
			"https://notes.apps.example.test",
		},
		AppOriginsFile:  claimsPath,
		AssetFiles:      files,
		AssetTLSDir:     assetTLSDirectory(t),
		AssetServiceDNS: testAssetServiceDNS,
	})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	address, reason := server.frameAddress(installedEntry(t))
	if address == "" {
		t.Fatalf("frame address = %q (%s), want a signed address", address, reason)
	}
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe with dual-origin claims = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusOK || served.Body.String() != "<html>v2</html>" {
		t.Fatalf("entry asset with dual-origin claims = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}
	for _, wrong := range []string{"notes.apps.example.test", "other.apps.example.test"} {
		if served := serveAsset(server, requestFor(address, wrong)); served.Code != http.StatusForbidden {
			t.Fatalf("asset on wrong origin %q = %d %q, want %d", wrong, served.Code, served.Body.String(), http.StatusForbidden)
		}
	}

	writeOriginClaims(t, claimsPath, dualOriginNotesOnlyClaims)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusServiceUnavailable || response.Body.Len() != 0 {
		t.Fatalf("private probe after withdrawing files = %d %q, want empty %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusNotFound {
		t.Fatalf("asset after withdrawing files = %d %q, want %d", served.Code, served.Body.String(), http.StatusNotFound)
	}
	writeOriginClaims(t, claimsPath, dualOriginClaims)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after restoring files = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}

	writeOriginClaims(t, claimsPath, dualOriginDrainingClaims)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusServiceUnavailable || response.Body.Len() != 0 {
		t.Fatalf("private probe with draining files claims = %d %q, want empty %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusNotFound {
		t.Fatalf("asset with draining files claims = %d %q, want %d", served.Code, served.Body.String(), http.StatusNotFound)
	}
	writeOriginClaims(t, claimsPath, dualOriginClaims)
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after restoring files claims = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
}

type mutableAppsSource struct {
	items []apphost.Contribution
}

func (m *mutableAppsSource) Contributions(context.Context) ([]apphost.Contribution, error) {
	return append([]apphost.Contribution(nil), m.items...), nil
}

// TestAssetOriginBindingsClearWhenRegistryWithdraws checks a loaded binding is
// dropped when a later read of the current registry no longer names the app,
// even when the registry still contains another application (DASH-C-76,
// KOSD-C-130).
func TestAssetOriginBindingsClearWhenRegistryWithdraws(t *testing.T) {
	contributions := assetContributions()
	source := &mutableAppsSource{items: contributions}
	files := apphost.NewMemoryAssets()
	if err := files.Publish("files-ext", "2.0.0", "sha256:aaaa", map[string][]byte{
		"index.html": []byte("<html>v2</html>"),
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	server, err := New(Config{
		Upstream:        &url.URL{Scheme: "http", Host: "control.example.test"},
		ConsoleOrigin:   "https://console.example.test",
		FrameOrigins:    []string{"https://files.apps.example.test"},
		Apps:            source,
		AssetFiles:      files,
		AssetTLSDir:     assetTLSDirectory(t),
		AssetServiceDNS: testAssetServiceDNS,
	})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	address, _ := server.frameAddress(installedEntry(t))
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe with the bound registry = %d, want %d", response.Code, http.StatusNoContent)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusOK {
		t.Fatalf("asset with the bound registry = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}

	source.items = []apphost.Contribution{contributions[1]}
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("private probe after withdrawing the app = %d %q, want %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusNotFound {
		t.Fatalf("asset after withdrawing the app = %d %q, want %d", served.Code, served.Body.String(), http.StatusNotFound)
	}

	source.items = contributions
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after restoring the app = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusOK {
		t.Fatalf("asset after restoring the app = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}
}

// TestAssetTrustFailureRejectsAssetsAndRecovers checks a missing BFF ca.crt
// answers the private probe with empty 503 and refuses a valid asset request,
// and both recover after the CA is restored (KOSD-C-130, ADM-C-77).
func TestAssetTrustFailureRejectsAssetsAndRecovers(t *testing.T) {
	files := apphost.NewMemoryAssets()
	if err := files.Publish("files-ext", "2.0.0", "sha256:aaaa", map[string][]byte{
		"index.html": []byte("<html>v2</html>"),
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	server, err := New(Config{
		Upstream:        &url.URL{Scheme: "http", Host: "control.example.test"},
		ConsoleOrigin:   "https://console.example.test",
		FrameOrigins:    []string{"https://files.apps.example.test"},
		Apps:            apphost.MemorySource(assetContributions()),
		AssetFiles:      files,
		AssetTLSDir:     assetTLSDirectory(t),
		AssetServiceDNS: testAssetServiceDNS,
	})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	address, _ := server.frameAddress(installedEntry(t))
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusOK {
		t.Fatalf("asset before the trust failure = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}
	caPath := filepath.Join(server.assetTLSDir, "ca.crt")
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatalf("read ca.crt: %v", err)
	}
	if err := os.Remove(caPath); err != nil {
		t.Fatalf("remove ca.crt: %v", err)
	}
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusServiceUnavailable || response.Body.Len() != 0 {
		t.Fatalf("private probe without ca.crt = %d %q, want empty %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusServiceUnavailable {
		t.Fatalf("asset without ca.crt = %d %q, want %d", served.Code, served.Body.String(), http.StatusServiceUnavailable)
	}
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatalf("restore ca.crt: %v", err)
	}
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after restoring ca.crt = %d %q, want %d", response.Code, response.Body.String(), http.StatusNoContent)
	}
	if served := serveAsset(server, requestFor(address, "files.apps.example.test")); served.Code != http.StatusOK {
		t.Fatalf("asset after restoring ca.crt = %d %q, want %d", served.Code, served.Body.String(), http.StatusOK)
	}
}

// TestAssetReadyChecksNestedIndexPermissions checks a nested application
// directory that becomes unreadable under ordinary file permissions answers an
// empty 503 and returns to an empty 204 once readable again (KOSD-C-130).
func TestAssetReadyChecksNestedIndexPermissions(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod permissions are bypassed by root")
	}
	root := t.TempDir()
	application := filepath.Join(root, "files-ext", "files")
	if err := os.MkdirAll(filepath.Join(application, "2.0.0", "sha256:aaaa"), 0o755); err != nil {
		t.Fatalf("create the nested asset index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(application, "2.0.0", "sha256:aaaa", "index.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatalf("write the nested asset: %v", err)
	}
	server := readyServer(t, func(config *Config) {
		config.AssetFiles = &apphost.DirAssets{Root: root}
	})
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe before chmod = %d, want %d", response.Code, http.StatusNoContent)
	}
	if err := os.Chmod(application, 0o000); err != nil {
		t.Fatalf("make the nested application directory unreadable: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(application, 0o755) })
	response := probeAssetReady(server.InternalHandler())
	if response.Code != http.StatusServiceUnavailable || response.Body.Len() != 0 {
		t.Fatalf("private probe with unreadable nested application = %d %q, want empty %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
	if err := os.Chmod(application, 0o755); err != nil {
		t.Fatalf("restore the nested application directory: %v", err)
	}
	if response := probeAssetReady(server.InternalHandler()); response.Code != http.StatusNoContent {
		t.Fatalf("private probe after restoring access = %d, want %d", response.Code, http.StatusNoContent)
	}
}

// relativeIconApp is one installed application that declares its icon as a
// package-relative path, like notesApp.
func relativeIconApp(t *testing.T) apphost.Contribution {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": "notes", "name": "Notes", "version": "2.0.0",
		"icon":  "assets/icon.svg",
		"entry": "https://notes.apps.example.test/index.html",
		"window": map[string]any{
			"width": 800, "height": 600, "minWidth": 320, "minHeight": 240,
			"resizable": true, "mode": "single", "defaultState": "normal",
		},
		"permissions": []string{},
	})
	if err != nil {
		t.Fatalf("encode the manifest: %v", err)
	}
	return apphost.Contribution{
		Extension: "notes-ext", Component: "notes", Phase: apphost.PhaseReady,
		Digest: "sha256:bbbb", Manifest: raw,
	}
}

// TestApplicationsSignPackageRelativeIcons checks the application list and the
// single read mint a signed /app-assets icon address for a package-relative icon
// and leave the manifest icon untouched (KOSD-C-73).
func TestApplicationsSignPackageRelativeIcons(t *testing.T) {
	front, cookies, _, server := signedFrontServer(t, nil, []apphost.Contribution{relativeIconApp(t)})
	files := apphost.NewMemoryAssets()
	if err := files.Publish("notes-ext", "2.0.0", "sha256:bbbb", map[string][]byte{
		"assets/icon.svg": []byte("<svg>notes</svg>"),
	}); err != nil {
		t.Fatalf("publish the package assets: %v", err)
	}
	server.assetFiles = files

	response, answer := do(t, front, http.MethodGet, appsPath, cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("applications = %d %v", response.StatusCode, answer)
	}
	items, _ := answer["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("applications = %v, want one installed application", answer["items"])
	}
	entry, _ := items[0].(map[string]any)
	if entry["icon"] != "assets/icon.svg" {
		t.Fatalf("icon = %v, want the manifest icon unchanged", entry["icon"])
	}
	iconAddress, _ := entry["iconAddress"].(string)
	if !strings.HasPrefix(iconAddress,
		"https://notes.apps.example.test/app-assets/notes-ext/notes/2.0.0/sha256:bbbb/assets/icon.svg?") {
		t.Fatalf("iconAddress = %q, want a signed /app-assets icon address on the application origin", iconAddress)
	}
	if served := serveAsset(server, requestFor(iconAddress, "notes.apps.example.test")); served.Code != http.StatusOK ||
		served.Body.String() != "<svg>notes</svg>" {
		t.Fatalf("signed icon = %d %q, want the package icon served", served.Code, served.Body.String())
	}

	_, single := do(t, front, http.MethodGet, appsPath+"/notes", cookies.Get("Cookie"), nil)
	if single["iconAddress"] != iconAddress {
		t.Fatalf("single application iconAddress = %v, want %q", single["iconAddress"], iconAddress)
	}
}

// TestApplicationsLeaveAbsoluteIconsUnsigned checks an icon already declared as
// an absolute same-origin address is not given a second signed address.
func TestApplicationsLeaveAbsoluteIconsUnsigned(t *testing.T) {
	front, cookies, _, server := signedFrontServer(t, nil, []apphost.Contribution{fileApp(t)})
	server.assetFiles = apphost.NewMemoryAssets()
	_, answer := do(t, front, http.MethodGet, appsPath, cookies.Get("Cookie"), nil)
	items, _ := answer["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("applications = %v, want one installed application", answer["items"])
	}
	entry, _ := items[0].(map[string]any)
	if _, present := entry["iconAddress"]; present {
		t.Fatalf("entry = %v, want no iconAddress for an absolute icon", entry)
	}
}
