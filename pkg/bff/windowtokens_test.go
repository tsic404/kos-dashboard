package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
)

// tokenControl is the control-plane double these cases drive: it mints one
// window token per handshake and can refuse the revocation, so a case can prove
// a close the control plane could not record stays retryable (KOSD-C-75).
type tokenControl struct {
	mu      sync.Mutex
	minted  int
	revoked []string
	refuse  bool
}

// setRefuse decides whether the next revocation is refused.
func (c *tokenControl) setRefuse(refuse bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refuse = refuse
}

// revocations lists the windows whose tokens the control plane ended.
func (c *tokenControl) revocations() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.revoked...)
}

// serveWindowToken answers one mint or revocation.
func (c *tokenControl) serveWindowToken(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Method == http.MethodDelete {
		if c.refuse {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"service_unavailable","message":"token table unavailable","stage":"authorize"}}`))
			return
		}
		c.revoked = append(c.revoked, strings.TrimPrefix(r.URL.Path, WindowTokenPath+"/"))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Header.Get("Authorization") != "Bearer session-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	c.minted++
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token":     fmt.Sprintf("window-token-%d", c.minted),
		"expiresAt": time.Now().UTC().Add(time.Hour),
	})
}

// startTokenFront serves the front over the token control plane and signs one
// account in through it.
func startTokenFront(t *testing.T, clock *windowClock, control *tokenControl, contributions ...apphost.Contribution) (*httptest.Server, http.Header) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/login":
			_, _ = w.Write([]byte(`{"token":"session-token","username":"alice","role":"Owner"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/auth/session":
			_, _ = w.Write([]byte(`{"username":"alice"}`))
		case strings.HasPrefix(r.URL.Path, WindowTokenPath):
			control.serveWindowToken(w, r)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"missing","stage":"read"}}`))
		}
	}))
	t.Cleanup(upstream.Close)
	base, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse the upstream URL: %v", err)
	}
	server, err := New(Config{
		Upstream:      base,
		Apps:          apphost.MemorySource(contributions),
		Now:           clock.read,
		ConsoleOrigin: "https://console.example.test",
	})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)

	response, body := do(t, front, http.MethodPost, "/api/v1/auth/login", "", strings.NewReader(`{"username":"alice","password":"secret"}`))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login = %d %v", response.StatusCode, body)
	}
	pairs := make([]string, 0, 2)
	csrf := ""
	for _, cookie := range response.Cookies() {
		pairs = append(pairs, cookie.Name+"="+cookie.Value)
		if cookie.Name == csrfCookie {
			csrf = cookie.Value
		}
	}
	if csrf == "" {
		t.Fatal("login set no CSRF token")
	}
	cookies := http.Header{}
	cookies.Set("Cookie", strings.Join(pairs, "; "))
	cookies.Set(csrfHeader, csrf)
	return front, cookies
}

// handshakeWindow runs the application handshake of one opened instance, so the
// instance holds a token the control plane minted.
func handshakeWindow(t *testing.T, front *httptest.Server, cookies http.Header, instance map[string]any) {
	t.Helper()
	response, answer := windowRequest(t, front, cookies, http.MethodPost,
		"/api/v1/windows/"+instance["id"].(string)+"/handshake", map[string]any{
			"origin":  instance["origin"],
			"nonce":   instance["handshakeNonce"],
			"message": []byte(`{"type":"ready"}`),
		})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("handshake = %d %v", response.StatusCode, answer)
	}
}

// openedInstance opens one desktop window and handshakes its application
// instance.
func openedInstance(t *testing.T, front *httptest.Server, cookies http.Header) (windowID string, instanceID string) {
	t.Helper()
	opened := openDesktopWindow(t, front, cookies, map[string]any{"app": "files", "path": "/files/a"})
	window := desktopWindowOf(t, opened)
	instance := opened["instance"].(map[string]any)
	handshakeWindow(t, front, cookies, instance)
	return window["id"].(string), instance["id"].(string)
}

// TestDesktopCloseRetriesWhenTheControlPlaneRefusedTheRevocation checks that a
// close the control plane could not record leaves the window open and the same
// close, retried, ends the token and the window (KOSD-C-75).
func TestDesktopCloseRetriesWhenTheControlPlaneRefusedTheRevocation(t *testing.T) {
	clock := &windowClock{now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	control := &tokenControl{}
	front, cookies := startTokenFront(t, clock, control,
		windowContribution(t, "files", apphost.WindowModeMulti, apphost.DefaultStateNormal, 800, 600, "/files"))
	windowID, instanceID := openedInstance(t, front, cookies)

	control.setRefuse(true)
	refused, answer := windowRequest(t, front, cookies, http.MethodDelete, desktopWindowPathOf(windowID), nil)
	if refused.StatusCode != http.StatusBadGateway {
		t.Fatalf("close a window whose token could not be ended = %d %v, want %d",
			refused.StatusCode, answer, http.StatusBadGateway)
	}
	_, listed := windowRequest(t, front, cookies, http.MethodGet, desktopWindowsPath, nil)
	if windows := windowsOfAnswer(t, listed); len(windows) != 1 || windows[0]["id"] != windowID {
		t.Fatalf("session after the refused close = %v, want the window still open", windows)
	}

	control.setRefuse(false)
	closed, answer := windowRequest(t, front, cookies, http.MethodDelete, desktopWindowPathOf(windowID), nil)
	if closed.StatusCode != http.StatusOK || len(windowsOfAnswer(t, answer)) != 0 {
		t.Fatalf("retried close = %d %v, want the window destroyed", closed.StatusCode, answer)
	}
	if revoked := control.revocations(); len(revoked) != 1 || revoked[0] != instanceID {
		t.Fatalf("revoked = %v, want the retried instance %q", revoked, instanceID)
	}
}

// TestRestartRetriesWhenTheControlPlaneRefusedTheRevocation checks that a
// restart whose revocation failed leaves the window in its error state, so the
// same restart can be retried and ends the previous token then (KOSD-C-75).
func TestRestartRetriesWhenTheControlPlaneRefusedTheRevocation(t *testing.T) {
	clock := &windowClock{now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	control := &tokenControl{}
	front, cookies := startTokenFront(t, clock, control,
		windowContribution(t, "files", apphost.WindowModeMulti, apphost.DefaultStateNormal, 800, 600, "/files"))
	windowID, instanceID := openedInstance(t, front, cookies)

	crashed, answer := windowRequest(t, front, cookies, http.MethodPost, desktopWindowPathOf(windowID)+"/crash",
		map[string]any{"reason": "renderer crashed"})
	if crashed.StatusCode != http.StatusOK {
		t.Fatalf("crash = %d %v", crashed.StatusCode, answer)
	}

	control.setRefuse(true)
	refused, answer := windowRequest(t, front, cookies, http.MethodPost, desktopWindowPathOf(windowID)+"/restart", nil)
	if refused.StatusCode != http.StatusBadGateway {
		t.Fatalf("restart whose revocation failed = %d %v, want %d",
			refused.StatusCode, answer, http.StatusBadGateway)
	}
	_, listed := windowRequest(t, front, cookies, http.MethodGet, desktopWindowsPath, nil)
	windows := windowsOfAnswer(t, listed)
	if len(windows) != 1 || windows[0]["state"] != "error" {
		t.Fatalf("session after the refused restart = %v, want the window still in its error state", windows)
	}

	control.setRefuse(false)
	restarted, answer := windowRequest(t, front, cookies, http.MethodPost, desktopWindowPathOf(windowID)+"/restart", nil)
	if restarted.StatusCode != http.StatusAccepted {
		t.Fatalf("retried restart = %d %v", restarted.StatusCode, answer)
	}
	if next := answer["instance"].(map[string]any)["id"].(string); next == "" || next == instanceID {
		t.Fatalf("instance after the retried restart = %q, want a fresh one", next)
	}
	if revoked := control.revocations(); len(revoked) != 1 || revoked[0] != instanceID {
		t.Fatalf("revoked = %v, want the previous instance %q", revoked, instanceID)
	}
}

// TestWindowCloseRetriesWhenTheControlPlaneRefusedTheRevocation checks the same
// recovery on the window route: a refused revocation leaves the instance open
// and a retried close ends it (KOSD-C-75).
func TestWindowCloseRetriesWhenTheControlPlaneRefusedTheRevocation(t *testing.T) {
	clock := &windowClock{now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	control := &tokenControl{}
	front, cookies := startTokenFront(t, clock, control,
		windowContribution(t, "files", apphost.WindowModeMulti, apphost.DefaultStateNormal, 800, 600, "/files"))
	_, instanceID := openedInstance(t, front, cookies)

	control.setRefuse(true)
	refused, answer := windowRequest(t, front, cookies, http.MethodDelete, "/api/v1/windows/"+instanceID, nil)
	if refused.StatusCode != http.StatusBadGateway {
		t.Fatalf("close whose revocation failed = %d %v, want %d",
			refused.StatusCode, answer, http.StatusBadGateway)
	}
	_, listed := windowRequest(t, front, cookies, http.MethodGet, windowsPath, nil)
	items, _ := listed["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("windows after the refused close = %v, want the instance still open", listed["items"])
	}

	control.setRefuse(false)
	closed, _ := windowRequest(t, front, cookies, http.MethodDelete, "/api/v1/windows/"+instanceID, nil)
	if closed.StatusCode != http.StatusNoContent {
		t.Fatalf("retried close = %d, want %d", closed.StatusCode, http.StatusNoContent)
	}
	if revoked := control.revocations(); len(revoked) != 1 || revoked[0] != instanceID {
		t.Fatalf("revoked = %v, want the retried instance %q", revoked, instanceID)
	}
}
