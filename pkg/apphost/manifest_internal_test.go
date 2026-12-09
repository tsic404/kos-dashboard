package apphost

import (
	"net/url"
	"testing"
)

func TestIsLoopback__RecognizesSecureContextHosts(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "::1", "LocalHost", "APP.localhost", "sub.localhost"} {
		if !isLoopback(host) {
			t.Errorf("isLoopback(%q) = false, want a secure-context host", host)
		}
	}
	for _, host := range []string{"files.apps.example.test", "example.com", "127.0.0.2", ""} {
		if isLoopback(host) {
			t.Errorf("isLoopback(%q) = true, want a non-loopback host", host)
		}
	}
}

// TestSameOrigin__ComparesSchemeAndHost checks the console-origin overlap
// judgement: an absolute address with the same scheme and host is the same
// origin, while another scheme, another host or an unparseable address is not
// (KOSD-F-18).
func TestSameOrigin__ComparesSchemeAndHost(t *testing.T) {
	left, err := url.Parse("https://files.apps.example.test/index.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !sameOrigin(left, "https://files.apps.example.test/other") {
		t.Fatal("the same scheme and host are not the same origin")
	}
	if sameOrigin(left, "http://files.apps.example.test/") {
		t.Fatal("another scheme is the same origin")
	}
	if sameOrigin(left, "https://other.example.test/") {
		t.Fatal("another host is the same origin")
	}
	if sameOrigin(left, "not a url") || sameOrigin(left, "") {
		t.Fatal("an unparseable or empty address is the same origin")
	}
}

// TestEntryScheme__JudgesTheTransport checks the one place plain HTTP is admitted:
// on a loopback host while the deployment allows it, and nowhere else
// (KOSD-C-73).
func TestEntryScheme__JudgesTheTransport(t *testing.T) {
	https, _ := url.Parse("https://files.apps.example.test/")
	if issue := entryScheme(https, false); issue != "" {
		t.Fatalf("HTTPS entry = %q, want no issue", issue)
	}
	loopbackHTTP, _ := url.Parse("http://127.0.0.1:9000/")
	if issue := entryScheme(loopbackHTTP, true); issue != "" {
		t.Fatalf("loopback HTTP with the deployment allowing it = %q, want no issue", issue)
	}
	if issue := entryScheme(loopbackHTTP, false); issue == "" {
		t.Fatal("loopback HTTP without the allowance was accepted")
	}
	remoteHTTP, _ := url.Parse("http://files.apps.example.test/")
	if issue := entryScheme(remoteHTTP, true); issue == "" {
		t.Fatal("non-loopback HTTP was accepted although the deployment allows it")
	}
}

// TestOriginAndBackendOrigin__ResolveTheirOrigins checks that an invalid entry or
// health address resolves no origin, so a malformed declaration is never
// surfaced as a usable one (KOSD-C-73, KOSD-C-87).
func TestOriginAndBackendOrigin__ResolveTheirOrigins(t *testing.T) {
	manifest := Manifest{
		ID: "files", Entry: "not a URL",
		Backend: &Backend{Type: "http", Health: "not a URL"},
	}
	if got := manifest.Origin(); got != "" {
		t.Fatalf("Origin of an invalid entry = %q, want none", got)
	}
	if got := manifest.BackendOrigin(); got != "" {
		t.Fatalf("BackendOrigin of an invalid health = %q, want none", got)
	}
	noBackend := Manifest{ID: "files", Entry: "https://files.apps.example.test/"}
	if got := noBackend.BackendOrigin(); got != "" {
		t.Fatalf("BackendOrigin with no backend = %q, want none", got)
	}
	emptyHealth := Manifest{Backend: &Backend{Type: "http"}}
	if got := emptyHealth.BackendOrigin(); got != "" {
		t.Fatalf("BackendOrigin with no health = %q, want none", got)
	}
	withBackend := Manifest{Entry: "https://files.apps.example.test/", Backend: &Backend{Type: "http", Health: "http://svc.example.test:8080/health"}}
	if got := withBackend.BackendOrigin(); got != "http://svc.example.test:8080" {
		t.Fatalf("BackendOrigin = %q, want the backend scheme and host", got)
	}
}

// TestNewID__DrawsADistinctURLSafeIdentity checks the identity the host hands a
// window: non-empty and distinct across draws (KOSD-C-75).
func TestNewID__DrawsADistinctURLSafeIdentity(t *testing.T) {
	seen := make(map[string]bool)
	for range 100 {
		id := newID()
		if id == "" || seen[id] {
			t.Fatalf("newID = %q, want a distinct non-empty identity", id)
		}
		seen[id] = true
	}
}

// TestDecodeReady__RefusesAnotherMessageType checks that a message that is not
// `ready` has no effect: the shape is rejected rather than interpreted
// (KOSD-C-75).
func TestDecodeReady__RefusesAnotherMessageType(t *testing.T) {
	if _, err := DecodeReady([]byte(`{"type":"other"}`)); err == nil {
		t.Fatal("a non-ready message was accepted")
	}
	if _, err := DecodeReady([]byte(`{"type":"ready","window":"files"}`)); err != nil {
		t.Fatalf("a ready message = %v, want it accepted", err)
	}
	if _, err := DecodeReady([]byte(`{"type":"ready","window":123}`)); err == nil {
		t.Fatal("a ready message with a non-string window was accepted")
	}
}

// TestParseExpiry__RefusesANonTimestamp checks the one failure the expiry read
// answers: a value that is not an integer timestamp is refused (KOSD-C-73).
func TestParseExpiry__RefusesANonTimestamp(t *testing.T) {
	if _, err := ParseExpiry("soon"); err == nil {
		t.Fatal("a non-timestamp expiry was accepted")
	}
	if _, err := ParseExpiry("12345"); err != nil {
		t.Fatalf("a timestamp expiry = %v, want it accepted", err)
	}
}

// TestSameOriginString__IsCaseInsensitive checks the handshake origin comparison
// admits a case-only difference while an empty side never matches
// (KOSD-C-75).
func TestSameOriginString__IsCaseInsensitive(t *testing.T) {
	if !sameOriginString("https://Files.Apps.Example.Test", "https://files.apps.example.test") {
		t.Fatal("a case-only origin difference is a mismatch")
	}
	if sameOriginString("", "https://files.apps.example.test") || sameOriginString("https://files.apps.example.test", "") {
		t.Fatal("an empty origin matched")
	}
	if sameOriginString("https://a.example.test", "https://b.example.test") {
		t.Fatal("another host matched")
	}
}

// TestSameSecret__ComparesWithoutTimingLeak checks the secret comparison answers
// equality and inequality, including an empty secret (KOSD-C-75).
func TestSameSecret__ComparesWithoutTimingLeak(t *testing.T) {
	if !sameSecret("abc", "abc") || sameSecret("abc", "abd") || sameSecret("", "x") {
		t.Fatal("sameSecret answered the wrong equality")
	}
	if !sameSecret("", "") {
		t.Fatal("two empty secrets are not equal")
	}
}

// TestDigestOf__NamesTheStoredForm checks one token value's stored form: a digest
// that never leaks the value back (KOSD-C-14).
func TestDigestOf__NamesTheStoredForm(t *testing.T) {
	if DigestOf("token") == DigestOf("other") || DigestOf("token") != DigestOf("token") {
		t.Fatal("DigestOf is not a stable distinct digest")
	}
	if DigestOf("token") == DigestOf("") {
		t.Fatal("two different values share a digest")
	}
}
