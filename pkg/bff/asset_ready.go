package bff

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
)

// The local readiness reasons KOSD-C-130 names. The private probe answers with
// an empty 503 for every one of them and never reports the reason.
var (
	errAssetIndexUnreadable      = errors.New("asset store is not readable")
	errAssetPolicyUnloaded       = errors.New("asset verification policy is not loaded")
	errAssetTrustUnloaded        = errors.New("asset credential key or trust material is not loaded")
	errAppOriginBindingsUnloaded = errors.New("application origin binding is not loaded")
)

// The install-delivered files the internal asset listener terminates TLS with
// (ADM-C-77). Both the TLS handshake and the readiness probe load one shared
// snapshot, so rotated material changes both together.
const (
	assetTLSCertFile = "tls.crt"
	assetTLSKeyFile  = "tls.key"
	assetTLSCAFile   = "ca.crt"
)

type assetTLSSnapshot struct {
	fingerprint [32]byte
	certificate tls.Certificate
}

// assetTLSMaterial is the one loaded version of the install-delivered TLS
// material. The TLS handshake and the readiness check call current on the same
// holder, so a Secret rotation cannot make the probe report ready for a
// certificate the listener did not load (KOSD-C-130, ADM-C-77).
type assetTLSMaterial struct {
	mu         sync.Mutex
	directory  string
	serviceDNS string
	loaded     *assetTLSSnapshot
}

func loadAssetTLSServerCertificate(directory string) (tls.Certificate, []byte, []byte, error) {
	if strings.TrimSpace(directory) == "" {
		return tls.Certificate{}, nil, nil, fmt.Errorf("%s is not loaded", assetTLSCertFile)
	}
	certPEM, err := os.ReadFile(filepath.Join(directory, assetTLSCertFile))
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	keyPEM, err := os.ReadFile(filepath.Join(directory, assetTLSKeyFile))
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, nil, nil, err
	}
	if len(pair.Certificate) == 0 {
		return tls.Certificate{}, nil, nil, fmt.Errorf("%s carries no certificate", assetTLSCertFile)
	}
	return pair, certPEM, keyPEM, nil
}

func loadAssetTLSSnapshot(directory, serviceDNS string, now time.Time) (*assetTLSSnapshot, error) {
	if strings.TrimSpace(serviceDNS) == "" {
		return nil, fmt.Errorf("the asset Service DNS name is not loaded")
	}
	pair, certPEM, keyPEM, err := loadAssetTLSServerCertificate(directory)
	if err != nil {
		return nil, err
	}
	caPEM, err := os.ReadFile(filepath.Join(directory, assetTLSCAFile))
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return nil, fmt.Errorf("%s is outside its validity period", assetTLSCertFile)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("%s carries no certificate", assetTLSCAFile)
	}
	for rest := caPEM; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("%s carries a %s block", assetTLSCAFile, block.Type)
		}
	}
	intermediates := x509.NewCertPool()
	for _, raw := range pair.Certificate[1:] {
		certificate, err := x509.ParseCertificate(raw)
		if err != nil {
			return nil, err
		}
		intermediates.AddCert(certificate)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		DNSName:       serviceDNS,
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   now,
	}); err != nil {
		return nil, err
	}
	hash := sha256.New()
	_, _ = hash.Write(certPEM)
	_, _ = hash.Write(keyPEM)
	_, _ = hash.Write(caPEM)
	snapshot := &assetTLSSnapshot{certificate: pair}
	copy(snapshot.fingerprint[:], hash.Sum(nil))
	return snapshot, nil
}

// serverCertificate returns the certificate the TLS listener presents. The
// server handshake needs only tls.crt/tls.key: client verification and the
// readiness probe judge the CA and Service DNS separately, so a missing BFF
// ca.crt still lets the private probe answer its required empty 503.
func (m *assetTLSMaterial) serverCertificate() (*tls.Certificate, error) {
	pair, _, _, err := loadAssetTLSServerCertificate(m.directory)
	if err != nil {
		return nil, err
	}
	return &pair, nil
}

func (m *assetTLSMaterial) current(now time.Time) (*tls.Certificate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snapshot, err := loadAssetTLSSnapshot(m.directory, m.serviceDNS, now)
	if err != nil {
		return nil, err
	}
	if m.loaded == nil || m.loaded.fingerprint != snapshot.fingerprint {
		m.loaded = snapshot
	}
	return &m.loaded.certificate, nil
}

// AssetTLSConfig returns the TLS configuration of the internal asset listener.
// The handshake asks the same material holder the readiness probe checks.
func (s *Server) AssetTLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			if s.assetTLS == nil {
				return nil, errAssetTrustUnloaded
			}
			return s.assetTLS.serverCertificate()
		},
	}
}

// assetReady answers the private readiness probe KOSD-C-130 defines for
// Service/kos-dashboard-assets:https. Only an empty-body 204 is ready; any
// failed local precondition answers an empty-body 503.
func (s *Server) assetReady(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := s.checkAssetReadiness(); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkAssetReadiness confirms locally what the probe promises: the mounted
// asset index is readable, the verification policy, the credential key and
// trust material and the application origin bindings are loaded. Process
// liveness or an open port never stands in for these (KOSD-C-130).
func (s *Server) checkAssetReadiness() error {
	if err := s.checkAssetIndex(); err != nil {
		return err
	}
	if !s.assetPolicyLoaded() {
		return errAssetPolicyUnloaded
	}
	if err := s.checkAssetTrustMaterial(); err != nil {
		return err
	}
	if !s.appOriginBindingsLoaded() {
		return errAppOriginBindingsUnloaded
	}
	return nil
}

// checkAssetIndex confirms the mounted asset root and the current index under
// it can be read now.
func (s *Server) checkAssetIndex() error {
	if s.assetFiles == nil {
		return errAssetIndexUnreadable
	}
	indexer, ok := s.assetFiles.(apphost.AssetIndexer)
	if !ok {
		return errAssetIndexUnreadable
	}
	if err := indexer.CheckIndex(); err != nil {
		return fmt.Errorf("%w: %v", errAssetIndexUnreadable, err)
	}
	return nil
}

// assetPolicyLoaded reports the verification policy the front loaded: the
// console origin a frame may belong to and the asset address lifetime.
func (s *Server) assetPolicyLoaded() bool {
	return isOrigin(s.validation.ConsoleOrigin) && s.assetTTL > 0
}

// checkAssetTrustMaterial confirms the credential-verifying key and trust
// material are loaded: the seal key signs and verifies asset credentials, and
// the install-delivered certificate, key and CA must pair up, cover the fixed
// Service DNS name and verify now.
func (s *Server) checkAssetTrustMaterial() error {
	if len(s.sealKey) != sessionKeySize {
		return errAssetTrustUnloaded
	}
	if s.assetTLS == nil {
		return errAssetTrustUnloaded
	}
	if _, err := s.assetTLS.current(s.now()); err != nil {
		return fmt.Errorf("%w: %v", errAssetTrustUnloaded, err)
	}
	return nil
}
