package main

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
)

// TestMain re-enters the real command under KOSD_MAIN_UNDER_TEST so the tests
// can drive main and run's serving path on a free loopback port (the standard
// Go re-exec idiom). Without the marker the ordinary tests run.
func TestMain(m *testing.M) {
	if os.Getenv("KOSD_MAIN_UNDER_TEST") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// validOptions is the least configuration the process can serve with.
func validOptions() options {
	return options{
		upstream:        "http://127.0.0.1:8081",
		consoleOrigin:   "https://console.example.test",
		appAssetsRoot:   "/var/lib/kos/assets",
		assetServiceDNS: defaultAssetServiceDNS,
		appOriginsFile:  defaultAppOriginsFile,
	}
}

// TestFrameOriginRepeats checks that every -frame-origin the operator names is
// kept: the flag is documented as repeatable and the front frames each origin
// (KOSD-F-18).
func TestFrameOriginRepeats(t *testing.T) {
	parsed, err := parseOptions([]string{
		"-frame-origin", "https://a.example.test",
		"-frame-origin=https://b.example.test",
		"-console-origin", "https://console.example.test",
		"-app-assets-root", "/var/lib/kos/assets",
	})
	if err != nil {
		t.Fatalf("parse the options: %v", err)
	}
	if len(parsed.frameOrigins) != 2 ||
		parsed.frameOrigins[0] != "https://a.example.test" ||
		parsed.frameOrigins[1] != "https://b.example.test" {
		t.Fatalf("frame origins = %v, want both named origins", parsed.frameOrigins)
	}
}

// TestOptionsFrameNothingByDefault checks the front frames only the origins an
// operator named (KOSD-F-18).
func TestOptionsFrameNothingByDefault(t *testing.T) {
	parsed, err := parseOptions(nil)
	if err != nil {
		t.Fatalf("parse the options: %v", err)
	}
	if len(parsed.frameOrigins) != 0 {
		t.Fatalf("frame origins = %v, want none", parsed.frameOrigins)
	}
	if parsed.address != ":8080" || parsed.upstream != "http://127.0.0.1:8081" || parsed.secure {
		t.Fatalf("options = %+v, want the documented defaults", parsed)
	}
}

// TestFrameOriginRefusesAnEmptyOrigin checks the flag cannot silently admit a
// frameless entry an operator typed by mistake.
func TestFrameOriginRefusesAnEmptyOrigin(t *testing.T) {
	if _, err := parseOptions([]string{"-frame-origin", ""}); err == nil {
		t.Fatal("an empty -frame-origin is accepted")
	}
}

// TestValidateRequiresTheConsoleOrigin checks the process refuses to start
// without the origin that keeps application entries off the console (KOSD-F-18).
func TestValidateRequiresTheConsoleOrigin(t *testing.T) {
	config := validOptions()
	config.consoleOrigin = ""
	err := config.validate()
	if err == nil {
		t.Fatal("the process started without -console-origin")
	}

	config.consoleOrigin = "https://console.example.test/a/path"
	if err := config.validate(); err == nil {
		t.Fatal("a console origin with a path passed for an origin")
	}
}

// TestValidateRequiresTheAssetRoot checks the process refuses to start when it
// cannot serve the asset addresses it would sign (KOSD-C-73).
func TestValidateRequiresTheAssetRoot(t *testing.T) {
	config := validOptions()
	config.appAssetsRoot = ""
	if err := config.validate(); err == nil {
		t.Fatal("the process started without an asset root, so every window would open on an unserved address")
	}
}

// TestServerServesSignedAssetWithoutInternalListener checks the default local
// startup path (empty -asset-address) does not inherit the internal listener's
// /run/kos-dashboard defaults and still serves a signed asset once the session
// registry loaded its origin binding (KOSD-C-73, DASH-C-76).
func TestServerServesSignedAssetWithoutInternalListener(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "files-ext", "files", "1.0.0", "sha256:aaaa")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("create the package directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "icon.svg"), []byte("<svg>file</svg>"), 0o644); err != nil {
		t.Fatalf("write the asset: %v", err)
	}
	manifest, err := json.Marshal(map[string]any{
		"id": "files", "name": "Files", "version": "1.0.0",
		"icon":  "icon.svg",
		"entry": "https://files.apps.example.test/index.html",
		"window": map[string]any{
			"width": 800, "height": 600, "minWidth": 320, "minHeight": 240,
			"resizable": true, "mode": "single", "defaultState": "normal",
		},
		"permissions": []string{},
	})
	if err != nil {
		t.Fatalf("encode the manifest: %v", err)
	}
	payload, err := json.Marshal(map[string]any{"items": []apphost.Contribution{{
		Extension: "files-ext", Component: "files", Phase: apphost.PhaseReady,
		Digest: "sha256:aaaa", Manifest: manifest,
	}}})
	if err != nil {
		t.Fatalf("encode the application registry: %v", err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/login":
			_, _ = w.Write([]byte(`{"token":"session-token","username":"owner","role":"Owner"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/apps":
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)
	parsed, err := parseOptions([]string{
		"-upstream", upstream.URL,
		"-console-origin", "https://console.example.test",
		"-app-assets-root", root,
		"-frame-origin", "https://files.apps.example.test",
	})
	if err != nil {
		t.Fatalf("parse the options: %v", err)
	}
	if parsed.assetAddress != "" {
		t.Fatalf("asset address = %q, want the default disabled listener", parsed.assetAddress)
	}
	// An unset seal key draws a random one; the route still judges the address.
	server, _, err := newServer(parsed, nil)
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"username":"owner","password":"owner-password"}`))
	login.Header.Set("Content-Type", "application/json")
	loginResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginResponse, login)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login = %d %s, want %d", loginResponse.Code, loginResponse.Body.String(), http.StatusOK)
	}
	cookieValues := make([]string, 0, len(loginResponse.Result().Cookies()))
	for _, cookie := range loginResponse.Result().Cookies() {
		cookieValues = append(cookieValues, cookie.Name+"="+cookie.Value)
	}
	applications := httptest.NewRequest(http.MethodGet, "/api/v1/apps", nil)
	applications.Header.Set("Cookie", strings.Join(cookieValues, "; "))
	applicationsResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(applicationsResponse, applications)
	if applicationsResponse.Code != http.StatusOK {
		t.Fatalf("applications = %d %s, want %d", applicationsResponse.Code, applicationsResponse.Body.String(), http.StatusOK)
	}
	var registryAnswer struct {
		Items []struct {
			IconAddress string `json:"iconAddress"`
		} `json:"items"`
	}
	if err := json.Unmarshal(applicationsResponse.Body.Bytes(), &registryAnswer); err != nil || len(registryAnswer.Items) != 1 {
		t.Fatalf("applications answer = %s (err %v), want one signed icon", applicationsResponse.Body.String(), err)
	}
	iconAddress := registryAnswer.Items[0].IconAddress
	if iconAddress == "" {
		t.Fatal("applications answer carries no signed iconAddress")
	}
	assetURL, err := url.Parse(iconAddress)
	if err != nil {
		t.Fatalf("parse the signed icon address: %v", err)
	}
	assetRequest := httptest.NewRequest(http.MethodGet, assetURL.RequestURI(), nil)
	assetRequest.Host = assetURL.Host
	assetResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(assetResponse, assetRequest)
	if assetResponse.Code != http.StatusOK || assetResponse.Body.String() != "<svg>file</svg>" {
		t.Fatalf("signed asset = %d %q, want the configured asset", assetResponse.Code, assetResponse.Body.String())
	}
}

// TestValidate__RejectsAConsoleOriginWithAQueryOrFragment checks the
// console origin is judged as a bare origin: a query or a fragment would
// change the address the frame guard compares (KOSD-F-18).
func TestValidate__RejectsAConsoleOriginWithAQueryOrFragment(t *testing.T) {
	config := validOptions()
	config.consoleOrigin = "https://console.example.test/?kosd=1"
	if err := config.validate(); err == nil {
		t.Fatal("a console origin with a query passed for an origin")
	}

	config.consoleOrigin = "https://console.example.test/#top"
	if err := config.validate(); err == nil {
		t.Fatal("a console origin with a fragment passed for an origin")
	}
}

// TestValidate__RejectsAConsoleOriginWithoutASchemeOrHost checks a path-only or
// schemeless value is not an origin the frame guard can compare.
func TestValidate__RejectsAConsoleOriginWithoutASchemeOrHost(t *testing.T) {
	config := validOptions()
	config.consoleOrigin = "/console/only/a/path"
	if err := config.validate(); err == nil {
		t.Fatal("a path passed for an origin")
	}
}

// TestRun__FailsWhenTheConsoleOriginIsMissing checks run fails at start, before
// it builds the front, when the frame guard has no console origin (KOSD-F-18).
func TestRun__FailsWhenTheConsoleOriginIsMissing(t *testing.T) {
	args := []string{"-app-assets-root", t.TempDir()}
	if err := run(args); err == nil {
		t.Fatal("run served without a console origin")
	}
}

// TestRun__FailsOnAnUnknownFlag checks flag parsing errors surface as run's error.
func TestRun__FailsOnAnUnknownFlag(t *testing.T) {
	if err := run([]string{"-no-such-flag"}); err == nil {
		t.Fatal("run accepted an unknown flag")
	}
}

// TestNewServer__RejectsAnUpstreamWithoutASchemeOrHost checks the upstream base
// URL is judged before the front is built.
func TestNewServer__RejectsAnUpstreamWithoutASchemeOrHost(t *testing.T) {
	config := validOptions()
	config.upstream = "not-a-base-url"
	if _, _, err := newServer(config, nil); err == nil {
		t.Fatal("newServer accepted an upstream that is not a base URL")
	}
}

// TestSessionKey__ReadsTheConfiguredSealKey checks the environment key is
// decoded as the process seal key (KOSD-C-73).
func TestSessionKey__ReadsTheConfiguredSealKey(t *testing.T) {
	encoded := base64.RawStdEncoding.EncodeToString([]byte("a-configured-seal-key"))
	t.Setenv("KOS_DASHBOARD_SESSION_KEY", encoded)
	key, err := sessionKey()
	if err != nil {
		t.Fatalf("read the session key: %v", err)
	}
	if string(key) != "a-configured-seal-key" {
		t.Fatalf("session key = %q, want the decoded configured key", key)
	}
}

// TestSessionKey__DrawsRandomWhenUnset checks the process still starts (with a
// key that ends sessions on restart) when no key is configured.
func TestSessionKey__DrawsRandomWhenUnset(t *testing.T) {
	t.Setenv("KOS_DASHBOARD_SESSION_KEY", "")
	key, err := sessionKey()
	if err != nil {
		t.Fatalf("read the session key: %v", err)
	}
	if key != nil {
		t.Fatalf("session key = %q, want nil when unset", key)
	}
}

// TestSessionKey__RejectsAValueThatIsNotBase64 checks a misconfigured key fails
// at start rather than signing addresses with a corrupt key.
func TestSessionKey__RejectsAValueThatIsNotBase64(t *testing.T) {
	t.Setenv("KOS_DASHBOARD_SESSION_KEY", "!!!not base64!!!")
	if _, err := sessionKey(); err == nil {
		t.Fatal("a session key that is not base64 is accepted")
	}
}

// TestRun__StopsWhenTheAddressIsAlreadyBound checks run reports the bind failure
// instead of serving nothing quietly: the port is taken, so ListenAndServe fails.
func TestRun__StopsWhenTheAddressIsAlreadyBound(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind a port: %v", err)
	}
	defer func() { _ = listener.Close() }()
	args := []string{
		"-address", listener.Addr().String(),
		"-console-origin", "https://console.example.test",
		"-app-assets-root", t.TempDir(),
	}
	if err := run(args); err == nil {
		t.Fatal("run served on an address that was already bound")
	}
}
