// Package appwindow is the shared fixture of the window-application acceptance
// cases: it boots the acceptance control plane, signs an Owner in, composes the
// window-token routes a deployment serves, and drives one browser front over
// that control plane. The cases then read the front's own window sessions,
// signed asset addresses and asset answers, so the judged state is the front's,
// not a stub's.
package appwindow

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsic404/kosd/pkg/controlplane"
	"github.com/tsic404/kosd/tests/integration/harness"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/pkg/bff"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

// The account every case signs in, matching the other acceptance cases.
const (
	// OwnerName is the first Owner account.
	OwnerName = "owner"
	// OwnerPassword is that account's password after the first sign-in.
	OwnerPassword = "owner-password"
)

// TokenCall is one window-token mint the front asked the control plane for.
type TokenCall struct {
	// Application, Extension, WindowID and Origin are the bindings the front
	// named; Session is the console session it minted with.
	Application string
	Extension   string
	WindowID    string
	Origin      string
	Session     string
}

// TokenTrail is the window-token table the composed control plane keeps for one
// case: every mint the front asked for, and every revocation it ended.
type TokenTrail struct {
	mu      sync.Mutex
	minted  []TokenCall
	revoked []string
}

// Minted lists the mints in order.
func (t *TokenTrail) Minted() []TokenCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]TokenCall(nil), t.minted...)
}

// Revoked lists the window ids whose token the front ended.
func (t *TokenTrail) Revoked() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.revoked...)
}

// World is one acceptance control plane with an Owner signed in and the window
// token routes mounted in front of the account surface.
type World struct {
	// Cluster is the API server the control plane owns.
	Cluster *harness.Cluster
	// Shell is the composed control plane the front proxies.
	Shell *harness.Shell
	// Upstream is the account surface the front reads, with the window token
	// routes the app host needs.
	Upstream *url.URL
	// Tokens records the mints and revocations the front asked for.
	Tokens *TokenTrail
}

// Start boots the cluster, starts the composed control plane, signs the Owner in
// and mounts the window token routes a deployment serves. The front never mints
// a token the control plane would not know (KOSD-C-86), so the case composes
// those routes instead of letting the front invent one.
func Start(t *testing.T) *World {
	t.Helper()
	cluster := harness.Start(t)
	shell := cluster.StartShell(t)
	shell.SignInOwner(t, OwnerName, OwnerPassword)
	account, err := url.Parse(shell.Accounts.HTTP.URL)
	if err != nil {
		t.Fatalf("parse the control-plane URL: %v", err)
	}

	trail := &TokenTrail{}
	var minted atomic.Int64
	proxy := httputil.NewSingleHostReverseProxy(account)
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+bff.WindowTokenPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var request struct {
			Application string `json:"application"`
			Extension   string `json:"extension"`
			WindowID    string `json:"windowId"`
			Origin      string `json:"origin"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "bad window token request", http.StatusBadRequest)
			return
		}
		trail.mu.Lock()
		trail.minted = append(trail.minted, TokenCall{
			Application: request.Application, Extension: request.Extension,
			WindowID: request.WindowID, Origin: request.Origin,
			Session: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
		})
		trail.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":     fmt.Sprintf("window-token-%d", minted.Add(1)),
			"expiresAt": time.Now().UTC().Add(time.Hour),
		})
	})
	mux.HandleFunc("DELETE "+bff.WindowTokenPath+"/{window}", func(w http.ResponseWriter, r *http.Request) {
		trail.mu.Lock()
		trail.revoked = append(trail.revoked, r.PathValue("window"))
		trail.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.Handle("/", proxy)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	composed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse the composed control-plane URL: %v", err)
	}
	return &World{Cluster: cluster, Shell: shell, Upstream: composed, Tokens: trail}
}

// Front starts one browser front over the world's control plane and signs the
// Owner in through it. options carries the assets, source, audit trail and
// console origin the case chooses.
func (w *World) Front(t *testing.T, options front.Options, contributions ...apphost.Contribution) *front.Front {
	t.Helper()
	return front.StartWithOptions(t, w.Upstream, options, contributions...)
}

// Manifest renders one window application declaration (KOSD-C-73). origin is
// the application's own origin; empty uses https://<id>.apps.example.test.
func Manifest(id, version, origin string, permissions ...string) map[string]any {
	if origin == "" {
		origin = "https://" + id + ".apps.example.test"
	}
	if permissions == nil {
		permissions = []string{}
	}
	return map[string]any{
		"id": id, "name": id, "version": version,
		"icon":  origin + "/icon.svg",
		"entry": origin + "/index.html",
		"window": map[string]any{
			"width": 1024, "height": 720, "minWidth": 320, "minHeight": 240,
			"resizable": true, "mode": "multi", "defaultState": "normal",
		},
		"permissions": permissions,
	}
}

// Contribution wraps one manifest as an installed extension's contribution with
// the package digest its assets are addressed by.
func Contribution(t *testing.T, manifest map[string]any, digest string) apphost.Contribution {
	t.Helper()
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	id, _ := manifest["id"].(string)
	return apphost.Contribution{
		Extension: id + "-ext", Component: id, Phase: apphost.PhaseReady,
		Digest: digest, Manifest: raw,
	}
}

// Answer is one raw answer a case read from the front.
type Answer struct {
	// Status is the HTTP status.
	Status int
	// Body is the raw body.
	Body string
	// Header carries the response headers.
	Header http.Header
	// Cookies are the cookies the answer set.
	Cookies []*http.Cookie
	// SetCookies are the same cookies as the browser receives them, so a case
	// can judge the scope attributes a parsed cookie loses.
	SetCookies []string
}

// Request is what one raw request carries besides its method and target: the
// Host the browser addressed, the Origin it came from, extra headers and the
// cookies the browser holds.
type Request struct {
	Host    string
	Origin  string
	Header  http.Header
	Cookies []*http.Cookie
	Body    io.Reader
}

// Do sends one request to the front. target is a path and query, or an absolute
// address whose path and query are used; the front's test listener answers for
// every host, so Host names the origin the browser addressed.
func Do(t *testing.T, desktop *front.Front, method, target string, request Request) Answer {
	t.Helper()
	if parsed, err := url.Parse(target); err == nil && parsed.Scheme != "" {
		target = parsed.RequestURI()
	}
	httpRequest, err := http.NewRequest(method, desktop.Server.URL+target, request.Body)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, target, err)
	}
	if request.Host != "" {
		httpRequest.Host = request.Host
	}
	for name, values := range request.Header {
		for _, value := range values {
			httpRequest.Header.Add(name, value)
		}
	}
	if request.Origin != "" {
		httpRequest.Header.Set("Origin", request.Origin)
	}
	for _, cookie := range request.Cookies {
		httpRequest.AddCookie(cookie)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(httpRequest)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, target, err)
	}
	return Answer{
		Status: response.StatusCode, Body: string(body),
		Header: response.Header, Cookies: response.Cookies(),
		SetCookies: response.Header.Values("Set-Cookie"),
	}
}

// Open opens one window and returns the window, its signed frame address and the
// answer that carried both.
func Open(t *testing.T, desktop *front.Front, appID string) (map[string]any, string, front.Answer) {
	t.Helper()
	answer := desktop.CallJSON(http.MethodPost, "/api/v1/apps/"+appID+"/windows", map[string]any{})
	if answer.Status != http.StatusAccepted {
		t.Fatalf("open %s = %d %v, want %d", appID, answer.Status, answer.Body, http.StatusAccepted)
	}
	window := front.Window(t, answer)
	frame, _ := answer.Decoded["frame"].(string)
	if frame == "" {
		t.Fatalf("open %s carries no signed frame address: %v", appID, answer.Body)
	}
	return window, frame, answer
}

// OpenDesktop opens one window through the desktop route and returns the answer
// the shell mounts: the desktop window, its application instance and the signed
// frame address. The application route answers only the instance, which the
// window layer cannot mount on its own.
func OpenDesktop(t *testing.T, desktop *front.Front, appID string) front.Answer {
	t.Helper()
	answer := desktop.CallJSON(http.MethodPost, "/api/v1/desktop/windows", map[string]any{"app": appID})
	if answer.Status != http.StatusAccepted {
		t.Fatalf("open %s = %d %v, want %d", appID, answer.Status, answer.Body, http.StatusAccepted)
	}
	if frame, _ := answer.Decoded["frame"].(string); frame == "" {
		t.Fatalf("open %s carries no signed frame address: %v", appID, answer.Body)
	}
	return answer
}

// Instance reads the application instance out of an open answer.
func Instance(t *testing.T, answer front.Answer) map[string]any {
	t.Helper()
	instance, _ := answer.Decoded["instance"].(map[string]any)
	if instance == nil {
		t.Fatalf("open answer carries no instance: %v", answer.Body)
	}
	return instance
}

// Frame reads the signed frame address out of an open answer.
func Frame(t *testing.T, answer front.Answer) string {
	t.Helper()
	frame, _ := answer.Decoded["frame"].(string)
	if frame == "" {
		t.Fatalf("open answer carries no signed frame address: %v", answer.Body)
	}
	return frame
}

// WindowID reads one window's instance id.
func WindowID(t *testing.T, window map[string]any) string {
	t.Helper()
	id, _ := window["id"].(string)
	if id == "" {
		t.Fatalf("window carries no id: %v", window)
	}
	return id
}

// Nonce reads the handshake nonce the open answer handed the shell.
func Nonce(t *testing.T, window map[string]any) string {
	t.Helper()
	nonce, _ := window["handshakeNonce"].(string)
	if nonce == "" {
		t.Fatalf("window carries no handshake nonce: %v", window)
	}
	return nonce
}

// Handshake posts one `ready` message for a window from one origin.
func Handshake(t *testing.T, desktop *front.Front, window map[string]any, origin, message string) front.Answer {
	t.Helper()
	return HandshakeAs(t, desktop, window, origin, Nonce(t, window), message)
}

// HandshakeAs posts one `ready` message with the nonce the case chooses, so a
// message from the right origin without the window's nonce is observable.
func HandshakeAs(t *testing.T, desktop *front.Front, window map[string]any, origin, nonce, message string) front.Answer {
	t.Helper()
	return desktop.CallJSON(http.MethodPost, "/api/v1/windows/"+WindowID(t, window)+"/handshake",
		map[string]any{
			"origin": origin, "nonce": nonce, "message": []byte(message),
		})
}

// Ready renders the `ready` message one frame posts after its document loaded.
func Ready(windowID string) string {
	ready := map[string]any{"type": "ready"}
	if windowID != "" {
		ready["window"] = windowID
	}
	raw, _ := json.Marshal(ready)
	return string(raw)
}

// Windows reads the account's window instances.
func Windows(t *testing.T, desktop *front.Front) []map[string]any {
	t.Helper()
	answer := desktop.Call(http.MethodGet, "/api/v1/windows", nil)
	if answer.Status != http.StatusOK {
		t.Fatalf("list windows = %d %v", answer.Status, answer.Body)
	}
	raw, _ := answer.Decoded["items"].([]any)
	windows := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if window, ok := item.(map[string]any); ok {
			windows = append(windows, window)
		}
	}
	return windows
}

// WindowByID resolves one listed instance.
func WindowByID(windows []map[string]any, id string) (map[string]any, bool) {
	for _, window := range windows {
		if window["id"] == id {
			return window, true
		}
	}
	return nil, false
}

// OriginOf names the scheme and host of one address.
func OriginOf(t *testing.T, address string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		t.Fatalf("parse address %q: %v", address, err)
	}
	return strings.ToLower(parsed.Scheme + "://" + parsed.Host)
}

// HostOf names the host of one address.
func HostOf(t *testing.T, address string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		t.Fatalf("parse address %q: %v", address, err)
	}
	return parsed.Host
}

// Subresource rewrites one signed address to a sibling the way a browser
// resolves a relative reference: same directory, no query of its own.
func Subresource(t *testing.T, address, name string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatalf("parse address %q: %v", address, err)
	}
	parsed.RawQuery = ""
	parsed.Path = parsed.Path[:strings.LastIndex(parsed.Path, "/")+1] + name
	return parsed.String()
}

// Grant reads the subresource credential one served document left.
func Grant(t *testing.T, answer Answer) *http.Cookie {
	t.Helper()
	for _, cookie := range answer.Cookies {
		if cookie.Name == apphost.AssetGrantCookie {
			return cookie
		}
	}
	t.Fatalf("the document answer set no %s credential: %v", apphost.AssetGrantCookie, answer.Cookies)
	return nil
}

// SessionCookies reads the cookies the front's signed-in session holds, so a
// raw request can carry them.
func SessionCookies(t *testing.T, desktop *front.Front) []*http.Cookie {
	t.Helper()
	raw := desktop.Cookies.Get("Cookie")
	cookies, err := http.ParseCookie(raw)
	if err != nil {
		t.Fatalf("parse the session cookies %q: %v", raw, err)
	}
	return cookies
}

// LoginCookies signs one account in on a separate raw request and returns the
// cookies the answer set, so a case can read their scope.
func LoginCookies(t *testing.T, desktop *front.Front, username, password string) []*http.Cookie {
	t.Helper()
	cookies, _ := Login(t, desktop, username, password)
	return cookies
}

// Login signs one account in on a separate raw request and returns the cookies
// it set, both parsed and as the browser receives them.
func Login(t *testing.T, desktop *front.Front, username, password string) ([]*http.Cookie, []string) {
	t.Helper()
	body := strings.NewReader(`{"username":"` + username + `","password":"` + password + `"}`)
	answer := Do(t, desktop, http.MethodPost, "/api/v1/auth/login", Request{
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Body:   body,
	})
	if answer.Status != http.StatusOK {
		t.Fatalf("login %s = %d %v", username, answer.Status, answer.Body)
	}
	return answer.Cookies, answer.SetCookies
}

// CookieByName finds one set cookie.
func CookieByName(cookies []*http.Cookie, name string) (*http.Cookie, bool) {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie, true
		}
	}
	return nil, false
}

// Audit keeps the capability records the app host writes (KOSD-C-14).
type Audit struct {
	mu      sync.Mutex
	records []controlplane.AuditRecord
}

// Record implements controlplane.Auditor.
func (a *Audit) Record(_ context.Context, record controlplane.AuditRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.records = append(a.records, record)
	return nil
}

// Records lists the records in order.
func (a *Audit) Records() []controlplane.AuditRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]controlplane.AuditRecord(nil), a.records...)
}

// Find returns the records whose verb and result match; an empty verb matches
// every record.
func (a *Audit) Find(verb, result string) []controlplane.AuditRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	found := make([]controlplane.AuditRecord, 0, len(a.records))
	for _, record := range a.records {
		if verb != "" && record.Verb != verb {
			continue
		}
		if result != "" && record.Result != result {
			continue
		}
		found = append(found, record)
	}
	return found
}
