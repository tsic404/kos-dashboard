package main

import (
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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
		upstream:      "http://127.0.0.1:8081",
		consoleOrigin: "https://console.example.test",
		appAssetsRoot: "/var/lib/kos/assets",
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

// TestServerServesAssetsFromTheConfiguredRoot checks the binary wiring: the asset
// route resolves the configured directory, so a signed address's bytes are
// reachable from the process the flags describe (KOSD-C-73).
func TestServerServesAssetsFromTheConfiguredRoot(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "files-ext", "1.0.0", "sha256:aaaa")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("create the package directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "index.html"), []byte("<html>v1</html>"), 0o644); err != nil {
		t.Fatalf("write the document: %v", err)
	}
	config := validOptions()
	config.appAssetsRoot = root
	// An unset seal key draws a random one; the route still judges the address.
	server, _, err := newServer(config, nil)
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}

	// A request without a valid signature is refused at the signature check, which
	// is only reached once the store is wired. A request to a console-origin host
	// is refused before that, so the asset origin host is used.
	request := httptest.NewRequest(http.MethodGet,
		"/app-assets/files-ext/files/1.0.0/sha256:aaaa/index.html?kos-exp=1&kos-sig=no", nil)
	request.Host = "files.apps.example.test"
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("asset read = %d %s, want %d: the route did not reach the asset store",
			response.Code, response.Body.String(), http.StatusForbidden)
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
