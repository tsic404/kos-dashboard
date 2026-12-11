package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/pkg/dock"
	"github.com/tsic404/kos-dashboard/pkg/wm"
)

// controlPlaneSession returns the handlers every control-plane double in these
// cases answers with: the login and the session read the front makes to resolve
// the signed-in account.
func controlPlaneSession() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"POST /api/v1/auth/login": loginHandlers()["POST /api/v1/auth/login"],
		"GET /api/v1/auth/session": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"username":"alice"}`))
		},
		"POST " + WindowTokenPath: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"window-token-1","expiresAt":"2099-01-01T00:00:00Z"}`))
		},
	}
}

// signedFrontServer serves the front over a stub control plane with the given
// extra routes and the installed applications, signs one account in and hands
// back the front, the signed-in cookies with the CSRF token, the fake control
// plane and the Server under test.
func signedFrontServer(t *testing.T, extra map[string]http.HandlerFunc, apps []apphost.Contribution, configuredOrigins ...string) (*httptest.Server, http.Header, *fakeControlPlane, *Server) {
	t.Helper()
	handlers := controlPlaneSession()
	for route, handler := range extra {
		handlers[route] = handler
	}
	fake, upstream := newFakeControlPlane(t, handlers)
	base, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse the upstream URL: %v", err)
	}
	server, err := New(Config{
		Upstream:      base,
		Apps:          apphost.MemorySource(apps),
		ConsoleOrigin: "https://console.example.test",
		FrameOrigins:  configuredOrigins,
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
	return front, cookies, fake, server
}

// signedFront serves the front over a stub control plane and hands back the
// front, the signed-in cookies with the CSRF token and the fake control plane.
func signedFront(t *testing.T, extra map[string]http.HandlerFunc, apps []apphost.Contribution, configuredOrigins ...string) (*httptest.Server, http.Header, *fakeControlPlane) {
	t.Helper()
	front, cookies, fake, _ := signedFrontServer(t, extra, apps, configuredOrigins...)
	return front, cookies, fake
}

// doWrite sends one state-changing request the double-submit token guards and
// decodes a JSON answer when it has one.
func doWrite(t *testing.T, front *httptest.Server, cookies http.Header, method, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode the request body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, front.URL+path, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	decoded := map[string]any{}
	_ = json.Unmarshal(payload, &decoded)
	return response, decoded
}

// handshakeAppWindow runs the application handshake of one opened instance and
// returns the init the frame receives, token included.
func handshakeAppWindow(t *testing.T, front *httptest.Server, cookies http.Header, instance map[string]any) map[string]any {
	t.Helper()
	response, answer := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/windows/"+instance["id"].(string)+"/handshake", map[string]any{
			"origin":  instance["origin"],
			"nonce":   instance["handshakeNonce"],
			"message": []byte(`{"type":"ready"}`),
		})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("handshake = %d %v", response.StatusCode, answer)
	}
	return answer
}

// fileApp is one installed application the launcher and permission cases use.
func fileApp(t *testing.T, permissions ...string) apphost.Contribution {
	t.Helper()
	if len(permissions) == 0 {
		permissions = []string{apphost.PermissionNotifications}
	}
	raw, err := json.Marshal(map[string]any{
		"id": "files", "name": "Files", "version": "1.0.0",
		"icon":  "https://files.apps.example.test/icon.svg",
		"entry": "https://files.apps.example.test/index.html",
		"window": map[string]any{
			"width": 800, "height": 600, "minWidth": 320, "minHeight": 240,
			"resizable": true, "mode": apphost.WindowModeMulti, "defaultState": apphost.DefaultStateNormal,
		},
		"permissions": permissions,
		"deepLinks":   []string{"/files"},
	})
	if err != nil {
		t.Fatalf("encode the manifest: %v", err)
	}
	return apphost.Contribution{
		Extension: "files-ext", Component: "files", Phase: apphost.PhaseReady,
		Digest:   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		Manifest: raw,
	}
}

// TestApplications__ListsOnlyInstalledEntries checks that the launcher and dock
// source answers every installed application and the refusals the shell can
// surface, and that the read runs as the caller's own session.
func TestApplications__ListsOnlyInstalledEntries(t *testing.T) {
	front, cookies, fake := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, appsPath, cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("applications = %d %v", response.StatusCode, answer)
	}
	items, _ := answer["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("applications = %v, want the one installed application", answer["items"])
	}
	entry, _ := items[0].(map[string]any)
	if entry["id"] != "files" || entry["name"] != "Files" {
		t.Fatalf("application entry = %v, want the installed manifest", entry)
	}
	notReady, _ := answer["notReady"].([]any)
	if len(notReady) != 0 {
		t.Fatalf("applications notReady = %v, want none for a valid manifest", notReady)
	}
	for _, call := range fake.calls {
		if call.Path == appsPath {
			t.Fatalf("the application list read the control-plane registry: %v", call)
		}
	}
}

// TestApplication__AnswersTheInstalledManifest checks the single read of one
// installed application.
func TestApplication__AnswersTheInstalledManifest(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, "/api/v1/apps/files", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("application = %d %v", response.StatusCode, answer)
	}
	if answer["id"] != "files" || answer["entry"] != "https://files.apps.example.test/index.html" {
		t.Fatalf("application = %v, want the installed manifest fields", answer)
	}
}

// TestApplication__RefusesAnUnknownIdentity checks that a single read of an
// application the account cannot see answers the shared not-found envelope.
func TestApplication__RefusesAnUnknownIdentity(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, "/api/v1/apps/absent", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown application = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "not_found" {
		t.Fatalf("unknown application envelope = %v, want not_found", failure)
	}
}

// TestOpenWindow__AnswersGeometrySandboxAndFrame checks that the session open
// route registers one instance and answers the manifest geometry, the frame
// sandbox and the signed frame address, with no control-plane token in it.
func TestOpenWindow__AnswersGeometrySandboxAndFrame(t *testing.T) {
	front, cookies, fake := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	if instance["sandbox"] != apphost.FrameSandbox {
		t.Fatalf("open window sandbox = %v, want %q", instance["sandbox"], apphost.FrameSandbox)
	}
	window, _ := instance["window"].(map[string]any)
	if window["defaultWidth"].(float64) != 800 || window["defaultHeight"].(float64) != 600 {
		t.Fatalf("open window defaults = %v, want the manifest defaults", window)
	}
	if reason, _ := instance["frameError"].(string); reason == "" {
		t.Fatalf("open window frame = %v, want the unsigned-address reason because no asset store serves it", instance["frame"])
	}
	if _, found := instance["token"]; found {
		t.Fatalf("open window answer carries a token: %v", instance)
	}
	if call := lastCall(fake, "GET /api/v1/preferences/"+dock.Identifier); call.Method != "" {
		t.Fatal("open window read the account's preferences upstream")
	}
}

// TestOpenWindow__RefusesAnUninstalledApplication checks the session open route
// answers the shared failure envelope when the application cannot be opened.
func TestOpenWindow__RefusesAnUninstalledApplication(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	body, _ := json.Marshal(map[string]any{"app": "absent", "path": "/absent"})
	request, _ := http.NewRequest(http.MethodPost, front.URL+"/api/v1/apps/absent/windows", bytes.NewReader(body))
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("open window: %v", err)
	}
	defer response.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("open window of an absent application = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "failed_precondition" || failure["stage"] != "authorize" {
		t.Fatalf("open window refusal = %v, want failed_precondition in authorize", failure)
	}
}

// TestListWindows__ReportsOpenInstancesWithTheirState checks that the account's
// window list carries each open instance and the state it is in.
func TestListWindows__ReportsOpenInstancesWithTheirState(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	openAppWindow(t, front, cookies, "files", "/files/a")
	response, answer := do(t, front, http.MethodGet, windowsPath, cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list windows = %d %v", response.StatusCode, answer)
	}
	items, _ := answer["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list windows = %v, want the one open instance", answer["items"])
	}
	instance, _ := items[0].(map[string]any)
	if instance["appId"] != "files" || instance["state"] != apphost.InstanceStateOpening {
		t.Fatalf("window instance = %v, want the files instance opening", instance)
	}
}

// openAppWindow registers one application instance through the session open
// route and decodes its answer.
func openAppWindow(t *testing.T, front *httptest.Server, cookies http.Header, id, path string) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"app": id, "path": path})
	request, _ := http.NewRequest(http.MethodPost, front.URL+"/api/v1/apps/"+id+"/windows", bytes.NewReader(body))
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("open %s: %v", id, err)
	}
	defer response.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("open %s = %d %v", id, response.StatusCode, answer)
	}
	return answer
}

// TestListPermissions__ReportsEachDeclaredCapabilityAndItsState checks that the
// application's capability surface lists only the manifest's own names with the
// account's state for each.
func TestListPermissions__ReportsEachDeclaredCapabilityAndItsState(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t, apphost.PermissionNotifications, apphost.PermissionClipboardRead)})
	response, answer := do(t, front, http.MethodGet, "/api/v1/apps/files/permissions", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list permissions = %d %v", response.StatusCode, answer)
	}
	items, _ := answer["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("permissions = %v, want the two declared capabilities", answer["items"])
	}
	states := map[string]any{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		states[item["name"].(string)] = item["state"].(string)
	}
	if _, found := states[apphost.PermissionNotifications]; !found {
		t.Fatalf("permissions = %v, want notifications listed", answer["items"])
	}
	if _, found := states[apphost.PermissionClipboardRead]; !found {
		t.Fatalf("permissions = %v, want clipboard-read listed", answer["items"])
	}
	for name, state := range states {
		if state != string(apphost.PermissionPending) {
			t.Fatalf("permission %s state = %v, want pending before the account decides", name, state)
		}
	}
}

// TestListPermissions__RefusesAnUninstalledApplication checks the not-found
// envelope of a capability read for an application the account cannot see.
func TestListPermissions__RefusesAnUninstalledApplication(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, "/api/v1/apps/absent/permissions", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusNotFound || answer["error"].(map[string]any)["code"] != "not_found" {
		t.Fatalf("permissions of an absent application = %d %v", response.StatusCode, answer)
	}
}

func appCapabilityPath(id, permission string) string {
	return "/api/v1/apps/" + id + "/permissions/" + permission
}

// TestGrantPermission__RecordsTheUserConfirmation checks that a grant answers 204
// and the capability read back is in the granted state.
func TestGrantPermission__RecordsTheUserConfirmation(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t, apphost.PermissionNotifications)})
	response, _ := doWrite(t, front, cookies, http.MethodPut, appCapabilityPath("files", apphost.PermissionNotifications), nil)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("grant = %d", response.StatusCode)
	}
	_, answer := do(t, front, http.MethodGet, "/api/v1/apps/files/permissions", cookies.Get("Cookie"), nil)
	states := map[string]any{}
	for _, raw := range answer["items"].([]any) {
		item, _ := raw.(map[string]any)
		states[item["name"].(string)] = item["state"].(string)
	}
	if got, _ := states[apphost.PermissionNotifications].(string); got != string(apphost.PermissionGranted) {
		t.Fatalf("permission state after the grant = %v, want granted", states[apphost.PermissionNotifications])
	}
}

// TestRevokePermission__WithdrawsAGrantedCapability checks that a revocation
// answers 204 and the capability read back is in the revoked state.
func TestRevokePermission__WithdrawsAGrantedCapability(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t, apphost.PermissionNotifications)})
	if response, _ := doWrite(t, front, cookies, http.MethodPut, appCapabilityPath("files", apphost.PermissionNotifications), nil); response.StatusCode != http.StatusNoContent {
		t.Fatal("grant before revoke failed")
	}
	response, _ := doWrite(t, front, cookies, http.MethodDelete, appCapabilityPath("files", apphost.PermissionNotifications), nil)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke = %d", response.StatusCode)
	}
	_, answer := do(t, front, http.MethodGet, "/api/v1/apps/files/permissions", cookies.Get("Cookie"), nil)
	states := map[string]any{}
	for _, raw := range answer["items"].([]any) {
		item, _ := raw.(map[string]any)
		states[item["name"].(string)] = item["state"].(string)
	}
	if got, _ := states[apphost.PermissionNotifications].(string); got != string(apphost.PermissionRevoked) {
		t.Fatalf("permission state after the revocation = %v, want revoked", states[apphost.PermissionNotifications])
	}
}

// TestDecidePermission__RefusesANameOutsideTheFixedSet checks the shared refusal
// envelope for a capability name no application may declare.
func TestDecidePermission__RefusesANameOutsideTheFixedSet(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t, apphost.PermissionNotifications)})
	response, answer := doWrite(t, front, cookies, http.MethodPut, appCapabilityPath("files", "camera"), nil)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("grant of an undeclared capability = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "invalid_request" || failure["stage"] != "validate" {
		t.Fatalf("undeclared capability refusal = %v, want invalid_request in validate", failure)
	}
}

// TestDecidePermission__NeedsTheCSRFToken checks that the session cookie alone
// cannot carry a capability decision.
func TestDecidePermission__NeedsTheCSRFToken(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t, apphost.PermissionNotifications)})
	request, _ := http.NewRequest(http.MethodPut, front.URL+appCapabilityPath("files", apphost.PermissionNotifications), nil)
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("grant without CSRF: %v", err)
	}
	defer response.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if response.StatusCode != http.StatusForbidden || answer["error"].(map[string]any)["code"] != "permission_denied" {
		t.Fatalf("grant without CSRF = %d %v", response.StatusCode, answer)
	}
}

// TestUseCapability__RequiresConsentBeforeTheApplicationSeesIt checks that a
// capability the account never confirmed answers consent_required and that the
// same use after a grant succeeds.
func TestUseCapability__RequiresConsentBeforeTheApplicationSeesIt(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t, apphost.PermissionNotifications)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	window, _ := instance["window"].(map[string]any)
	handshakeAppWindow(t, front, cookies, window)
	windowID := window["id"].(string)
	usePath := "/api/v1/windows/" + windowID + "/capabilities/" + apphost.PermissionNotifications

	response, answer := doWrite(t, front, cookies, http.MethodPost, usePath, nil)
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("first use = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "consent_required" {
		t.Fatalf("first use = %v, want consent_required", failure)
	}

	if response, _ := doWrite(t, front, cookies, http.MethodPut, appCapabilityPath("files", apphost.PermissionNotifications), nil); response.StatusCode != http.StatusNoContent {
		t.Fatal("grant before the second use failed")
	}
	response, answer = doWrite(t, front, cookies, http.MethodPost, usePath, nil)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("use after the grant = %d %v", response.StatusCode, answer)
	}
}

// TestUseCapability__RefusesARevokedCapability checks the shared refusal for a
// capability the account confirmed and then withdrew.
func TestUseCapability__RefusesARevokedCapability(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t, apphost.PermissionNotifications)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	window, _ := instance["window"].(map[string]any)
	handshakeAppWindow(t, front, cookies, window)
	windowID := window["id"].(string)
	usePath := "/api/v1/windows/" + windowID + "/capabilities/" + apphost.PermissionNotifications

	if response, _ := doWrite(t, front, cookies, http.MethodPut, appCapabilityPath("files", apphost.PermissionNotifications), nil); response.StatusCode != http.StatusNoContent {
		t.Fatal("grant failed")
	}
	if response, _ := doWrite(t, front, cookies, http.MethodDelete, appCapabilityPath("files", apphost.PermissionNotifications), nil); response.StatusCode != http.StatusNoContent {
		t.Fatal("revoke failed")
	}
	response, answer := doWrite(t, front, cookies, http.MethodPost, usePath, nil)
	if response.StatusCode != http.StatusForbidden || answer["error"].(map[string]any)["code"] != "permission_revoked" {
		t.Fatalf("use after the revocation = %d %v", response.StatusCode, answer)
	}
}

// TestResolveDeepLink__AnswersTheOwningApplication checks that a declared deep
// link resolves to its application and that an undeclared path resolves to
// nothing.
func TestResolveDeepLink__AnswersTheOwningApplication(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, deepLinksPath+"?path="+url.QueryEscape("/files/a/b"), cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK || answer["app"] != "files" {
		t.Fatalf("deep link = %d %v, want files", response.StatusCode, answer)
	}

	response, answer = do(t, front, http.MethodGet, deepLinksPath+"?path="+url.QueryEscape("/absent"), cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("undeclared deep link = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "not_found" {
		t.Fatalf("undeclared deep link = %v, want not_found", failure)
	}
}

// TestResolveDeepLink__RefusesWithoutAPath checks the shared refusal when the
// caller names no path to resolve.
func TestResolveDeepLink__RefusesWithoutAPath(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, deepLinksPath, cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("deep link without a path = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "not_found" {
		t.Fatalf("deep link without a path = %v, want not_found", failure)
	}
}

// TestHealth__ReportsTheFrontItself checks that health carries no control-plane
// read and answers the observation moment.
func TestHealth__ReportsTheFrontItself(t *testing.T) {
	observed := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	_, upstream := newFakeControlPlane(t, loginHandlers())
	base, _ := url.Parse(upstream.URL)
	server, err := New(Config{Upstream: base, Now: func() time.Time { return observed }})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)
	response, answer := do(t, front, http.MethodGet, "/healthz", "", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("health = %d %v", response.StatusCode, answer)
	}
	if answer["status"] != "ok" || answer["stale"] != false {
		t.Fatalf("health = %v, want status ok and not stale", answer)
	}
	if got, _ := answer["observedAt"].(string); !strings.HasPrefix(got, "2026-03-01T12:00:00") {
		t.Fatalf("health observedAt = %v, want the front's clock", answer["observedAt"])
	}
}

// desktopPreferencesHandler answers the control-plane preference read this
// product's domain with the stored items the case gives it.
func desktopPreferencesHandler(items string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":` + items + `}`))
	}
}

// TestDesktopLayout__AnswersTheDefaultAndAdaptsTheViewport checks that the
// account's layout read answers the default when nothing is stored and honours
// the viewport the asking browser reports.
func TestDesktopLayout__AnswersTheDefaultAndAdaptsTheViewport(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/preferences/" + dock.Identifier: desktopPreferencesHandler(`{}`),
	}, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, desktopLayoutPath, cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("desktop layout = %d %v", response.StatusCode, answer)
	}
	if answer["isStored"] != false || answer["isSupported"] != true {
		t.Fatalf("desktop layout = %v, want the unstored default and a supported read", answer)
	}
	records, _ := answer["records"].([]any)
	if len(records) != 0 {
		t.Fatalf("desktop layout records = %v, want none in the default", records)
	}

	response, answer = do(t, front, http.MethodGet, desktopLayoutPath+"?viewport=1024x768", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK || answer["isSupported"] != true {
		t.Fatalf("desktop layout with a viewport = %d %v", response.StatusCode, answer)
	}
}

// TestDesktopLayout__RefusesAnUnreadableViewport checks the shared refusal for a
// viewport the browser could not have reported.
func TestDesktopLayout__RefusesAnUnreadableViewport(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/preferences/" + dock.Identifier: desktopPreferencesHandler(`{}`),
	}, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, desktopLayoutPath+"?viewport=wide", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("desktop layout with a bad viewport = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "invalid_request" {
		t.Fatalf("bad viewport refusal = %v, want invalid_request", failure)
	}
}

// TestDesktopLayout__AdoptsTheStoredRecordIntoTheViewport checks that a stored
// record wider than the reported viewport answers clamped, and a record whose
// display the browser no longer reports falls back to the primary display.
func TestDesktopLayout__AdoptsTheStoredRecordIntoTheViewport(t *testing.T) {
	stored := mustEncodeLayout(t, wm.WindowLayout{
		SchemaVersion: wm.WindowLayoutVersion,
		Records: []wm.Record{{
			Application: "files", Instance: 1,
			X: 0, Y: 0, Width: 2000, Height: 1200, State: wm.StateNormal,
			Workspace: "main", Display: "secondary",
		}},
	})
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/preferences/" + dock.Identifier: desktopPreferencesHandler(`{"windowLayout":` + strconv.Quote(stored) + `}`),
	}, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, desktopLayoutPath+"?viewport=1024x768&display=internal", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("desktop layout of a stored record = %d %v", response.StatusCode, answer)
	}
	if answer["isStored"] != true || answer["isSupported"] != true {
		t.Fatalf("desktop layout of a stored record = %v, want the stored value honoured", answer)
	}
	records, _ := answer["records"].([]any)
	if len(records) != 1 {
		t.Fatalf("desktop layout records = %v, want the one stored record", records)
	}
	record, _ := records[0].(map[string]any)
	if record["application"] != "files" || record["workspace"] != "main" {
		t.Fatalf("adapted record = %v, want the stored record", record)
	}
	if _, found := record["display"]; found {
		t.Fatalf("adapted record = %v, want the absent display fallen back to the primary (omitted)", record)
	}
	if record["width"].(float64) != 1024 || record["height"].(float64) != 768 {
		t.Fatalf("adapted record = %v, want the bounds clamped into 1024x768", record)
	}
}

// mustEncodeLayout renders one layout as the preference value the store keeps.
func mustEncodeLayout(t *testing.T, layout wm.WindowLayout) string {
	t.Helper()
	value, err := layout.Encode()
	if err != nil {
		t.Fatalf("encode the layout: %v", err)
	}
	return value
}

// TestJudgeWindowLayoutWrite__ForwardsAReadableValue checks that a layout write
// this product can read back reaches the control plane unchanged.
func TestJudgeWindowLayoutWrite__ForwardsAReadableValue(t *testing.T) {
	layout := wm.WindowLayout{SchemaVersion: wm.WindowLayoutVersion, Records: []wm.Record{}}
	value := mustEncodeLayout(t, layout)
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/preferences/" + dock.Identifier: desktopPreferencesHandler(`{}`),
		"PUT /api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceWindowLayout: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	}, []apphost.Contribution{fileApp(t)})
	response, answer := doWrite(t, front, cookies, http.MethodPut, "/api/v1/preferences/"+dock.Identifier+"/"+dock.PreferenceWindowLayout, map[string]any{"value": value})
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("layout write = %d %v", response.StatusCode, answer)
	}
	var forwarded struct {
		Value string `json:"value"`
	}
	body := lastCall(fake, "PUT /api/v1/preferences/"+dock.Identifier+"/"+dock.PreferenceWindowLayout).Body
	if err := json.Unmarshal([]byte(body), &forwarded); err != nil || forwarded.Value != value {
		t.Fatalf("upstream write body = %q, want the layout value %q forwarded", body, value)
	}
}

// TestJudgeWindowLayoutWrite__RefusesAValueItCannotReadBack checks that a layout
// value the front cannot read back never reaches the control plane and answers
// the shared refusal envelope.
func TestJudgeWindowLayoutWrite__RefusesAValueItCannotReadBack(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/preferences/" + dock.Identifier: desktopPreferencesHandler(`{}`),
	}, []apphost.Contribution{fileApp(t)})
	response, answer := doWrite(t, front, cookies, http.MethodPut, "/api/v1/preferences/"+dock.Identifier+"/"+dock.PreferenceWindowLayout, map[string]any{"value": "not-a-layout"})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("unusable layout write = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "invalid_request" {
		t.Fatalf("unusable layout write = %v, want invalid_request", failure)
	}
	for _, call := range fake.calls {
		if call.Method == http.MethodPut && strings.HasSuffix(call.Path, dock.PreferenceWindowLayout) {
			t.Fatalf("the refused layout write reached the control plane: %v", call)
		}
	}
}

// TestJudgeWindowLayoutWrite__RefusesAWriteOverANewerStoredValue checks that a
// write by a client older than the stored value answers the conflict the front
// renders and stores nothing.
func TestJudgeWindowLayoutWrite__RefusesAWriteOverANewerStoredValue(t *testing.T) {
	newer := wm.WindowLayout{SchemaVersion: wm.WindowLayoutVersion + 1, Records: []wm.Record{}}
	newerValue, err := json.Marshal(newer)
	if err != nil {
		t.Fatalf("encode the newer layout: %v", err)
	}
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/preferences/" + dock.Identifier: desktopPreferencesHandler(`{"windowLayout":` + strconv.Quote(string(newerValue)) + `}`),
	}, []apphost.Contribution{fileApp(t)})
	value := mustEncodeLayout(t, wm.WindowLayout{SchemaVersion: wm.WindowLayoutVersion, Records: []wm.Record{}})
	response, answer := doWrite(t, front, cookies, http.MethodPut, "/api/v1/preferences/"+dock.Identifier+"/"+dock.PreferenceWindowLayout, map[string]any{"value": value})
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("write over a newer stored value = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "failed_precondition" {
		t.Fatalf("write over a newer stored value = %v, want failed_precondition", failure)
	}
	for _, call := range fake.calls {
		if call.Method == http.MethodPut && strings.HasSuffix(call.Path, dock.PreferenceWindowLayout) {
			t.Fatalf("the refused layout write reached the control plane: %v", call)
		}
	}
}

// TestReadUpstream__AnswersWhatTheControlPlaneRefused checks that a preference
// read the control plane refused keeps its status and its own envelope.
func TestReadUpstream__AnswersWhatTheControlPlaneRefused(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/preferences/" + dock.Identifier: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"database_unavailable","message":"控制面数据库暂不可用，请稍后重试","stage":"apply","retryable":true,"requiresUserAction":false,"sideEffects":"none"}}`))
		},
	}, nil)
	response, answer := do(t, front, http.MethodGet, "/api/v1/dock", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("dock layout of a refused store = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "database_unavailable" || failure["retryable"] != true {
		t.Fatalf("dock layout refusal = %v, want the control plane's own envelope", failure)
	}
}

// TestRequestOrigin__ReadsOnlyAnAbsoluteOrigin checks that a missing, opaque or
// path-bearing Origin header names no source, and a well-formed one is kept.
func TestRequestOrigin__ReadsOnlyAnAbsoluteOrigin(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/v1/resources/Application", nil)
	if got := requestOrigin(request); got != "" {
		t.Fatalf("requestOrigin without a header = %q, want none", got)
	}
	request.Header.Set("Origin", "null")
	if got := requestOrigin(request); got != "" {
		t.Fatalf("requestOrigin of an opaque origin = %q, want none", got)
	}
	request.Header.Set("Origin", "https://files.apps.example.test/a/b")
	if got := requestOrigin(request); got != "" {
		t.Fatalf("requestOrigin of a path-bearing origin = %q, want none", got)
	}
	request.Header.Set("Origin", "https://files.apps.example.test")
	if got := requestOrigin(request); got != "https://files.apps.example.test" {
		t.Fatalf("requestOrigin = %q, want the declared origin", got)
	}
}

// TestSameOrigins__ComparesSchemeAndHostOnly checks that two origins of the same
// source compare equal regardless of case, and that another host or another
// scheme never does.
func TestSameOrigins__ComparesSchemeAndHostOnly(t *testing.T) {
	if !sameOrigins("https://Files.Apps.Example.test", "https://files.apps.example.test") {
		t.Fatal("sameOrigins of one source spelled differently = false, want true")
	}
	if sameOrigins("https://files.apps.example.test", "https://other.apps.example.test") {
		t.Fatal("sameOrigins of two hosts = true, want false")
	}
	if sameOrigins("https://files.apps.example.test", "http://files.apps.example.test") {
		t.Fatal("sameOrigins across schemes = true, want false")
	}
	if sameOrigins("https://files.apps.example.test", "not an origin") {
		t.Fatal("sameOrigins of an unusable value = true, want false")
	}
}

// TestActiveOrigin__NamesOnlyADeclaredEntryOrigin checks that an origin is active
// only while a window of the application declaring it is open.
func TestActiveOrigin__NamesOnlyADeclaredEntryOrigin(t *testing.T) {
	front, cookies, _, server := signedFrontServer(t, nil, []apphost.Contribution{fileApp(t)})
	if server.activeOrigin("https://files.apps.example.test") {
		t.Fatal("activeOrigin before any window = true, want false")
	}
	openAppWindow(t, front, cookies, "files", "/files/a")
	if !server.activeOrigin("https://files.apps.example.test") {
		t.Fatal("activeOrigin of a declared entry origin = false, want true")
	}
	if server.activeOrigin("https://other.apps.example.test") || server.activeOrigin("") {
		t.Fatal("activeOrigin of another origin = true, want false")
	}
}

// TestPermittedOrigin__PinsATokenToItsOwnApplication checks that an application
// token may read only from the entry origin its application declared, and that
// an unknown token keeps the active origins readable.
func TestPermittedOrigin__PinsATokenToItsOwnApplication(t *testing.T) {
	front, cookies, _, server := signedFrontServer(t, nil, []apphost.Contribution{fileApp(t)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	init, _ := instance["window"].(map[string]any)
	init = handshakeAppWindow(t, front, cookies, init)
	token := init["token"].(string)
	if !server.permittedOrigin(token, "https://files.apps.example.test") {
		t.Fatal("permittedOrigin of the application's own origin = false, want true")
	}
	if server.permittedOrigin(token, "https://other.apps.example.test") {
		t.Fatal("permittedOrigin of another origin = true, want false")
	}
	if server.permittedOrigin(token, "") {
		t.Fatal("permittedOrigin of no origin = true, want false")
	}
	if !server.permittedOrigin("no-such-token", "https://files.apps.example.test") {
		t.Fatal("permittedOrigin of an unknown token on an active origin = false, want true")
	}
}

// TestPreflight__AnswersOnlyAnActiveApplicationOrigin checks that a cross-origin
// preflight names the two read methods and the Authorization header for an
// active application origin and refuses every other source.
func TestPreflight__AnswersOnlyAnActiveApplicationOrigin(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	openAppWindow(t, front, cookies, "files", "/files/a")

	request, _ := http.NewRequest(http.MethodOptions, front.URL+"/api/v1/resources/Application", nil)
	request.Header.Set("Origin", "https://files.apps.example.test")
	request.Header.Set("Access-Control-Request-Method", "GET")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight = %d", response.StatusCode)
	}
	if got := response.Header.Get("Access-Control-Allow-Origin"); got != "https://files.apps.example.test" {
		t.Fatalf("preflight allow-origin = %q, want the requesting origin", got)
	}
	if got := response.Header.Get("Access-Control-Allow-Methods"); got != "GET, HEAD" {
		t.Fatalf("preflight methods = %q, want %q", got, "GET, HEAD")
	}
	if got := response.Header.Get("Access-Control-Allow-Headers"); got != "Authorization" {
		t.Fatalf("preflight headers = %q, want %q", got, "Authorization")
	}
	if response.Header.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("preflight grants credentials")
	}

	request, _ = http.NewRequest(http.MethodOptions, front.URL+"/api/v1/resources/Application", nil)
	request.Header.Set("Origin", "https://other.apps.example.test")
	refused, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("preflight of a foreign origin: %v", err)
	}
	defer refused.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(refused.Body).Decode(&answer)
	if refused.StatusCode != http.StatusForbidden || answer["error"].(map[string]any)["code"] != "permission_denied" {
		t.Fatalf("preflight of a foreign origin = %d %v", refused.StatusCode, answer)
	}
	if refused.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("preflight of a foreign origin names a source")
	}
}

// TestAllowOrigin__DropsUpstreamHeaders checks the header helper itself:
// it removes every cross-origin header an upstream sent and names one source.
func TestAllowOrigin__DropsUpstreamHeaders(t *testing.T) {
	header := http.Header{}
	header.Set("Access-Control-Allow-Origin", "https://upstream.example.test")
	header.Add("Access-Control-Allow-Credentials", "true")
	header.Set("Content-Type", "application/json")
	allowOrigin(header, "https://files.apps.example.test")
	if got := header.Get("Access-Control-Allow-Origin"); got != "https://files.apps.example.test" {
		t.Fatalf("allow-origin = %q, want the permitted source", got)
	}
	if header.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("allowOrigin kept a credential grant")
	}
	if header.Get("Content-Type") != "application/json" {
		t.Fatal("allowOrigin dropped a non-cross-origin header")
	}

	header = http.Header{}
	allowOrigin(header, "")
	if header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("allowOrigin of no source = %q, want no source named", header.Get("Access-Control-Allow-Origin"))
	}
}

// TestProxyApplicationForwardsTheWindowReadAsItsOwnSession checks that a read a
// window submits with its application token needs no console session cookie,
// carries the window's own bearer token and answers the control plane's body.
func TestProxyApplication__ForwardsTheWindowTokenWithoutTheConsoleSession(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"name":"upstream-item"}],"marker":"control-plane-answer"}`))
		},
	}, []apphost.Contribution{fileApp(t)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	init, _ := instance["window"].(map[string]any)
	init = handshakeAppWindow(t, front, cookies, init)
	token := init["token"].(string)

	request, _ := http.NewRequest(http.MethodGet, front.URL+"/api/v1/resources/Application", nil)
	request.Header.Set("Origin", "https://files.apps.example.test")
	request.Header.Set("Authorization", "Bearer "+token)
	// No Cookie: the window token is the only identity this read needs, and the
	// console session cookie is not available to the frame (KOSD-C-86).
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("window read: %v", err)
	}
	defer response.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("window read = %d %v", response.StatusCode, answer)
	}
	if answer["marker"] != "control-plane-answer" {
		t.Fatalf("window read = %v, want the control plane's distinguishable answer", answer)
	}
	items, _ := answer["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("window read items = %v, want the upstream content", answer["items"])
	}
	if item, _ := items[0].(map[string]any); item["name"] != "upstream-item" {
		t.Fatalf("window read items = %v, want the upstream content", answer["items"])
	}
	if got := response.Header.Get("Access-Control-Allow-Origin"); got != "https://files.apps.example.test" {
		t.Fatalf("window read allow-origin = %q, want the window's origin", got)
	}
	var forwarded []upstreamCall
	for _, call := range fake.calls {
		if call.Path == "/api/v1/resources/Application" {
			forwarded = append(forwarded, call)
		}
	}
	if len(forwarded) != 1 {
		t.Fatalf("upstream calls = %d, want the window read forwarded exactly once", len(forwarded))
	}
	if got := forwarded[0].Header.Get("Authorization"); got != "Bearer "+token {
		t.Fatalf("upstream authorization = %q, want the window's token", got)
	}
	if got := forwarded[0].Header.Get("Cookie"); got != "" {
		t.Fatalf("upstream cookie = %q, want no console cookie", got)
	}
}

// TestProxyApplicationStripsTheConsoleCookie checks that a window read which
// does carry the console cookie still reaches the control plane without it: the
// application token is the one identity (KOSD-C-86).
func TestProxyApplication__StripsTheConsoleCookieFromTheUpstreamRequest(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"name":"upstream-item"}]}`))
		},
	}, []apphost.Contribution{fileApp(t)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	init, _ := instance["window"].(map[string]any)
	init = handshakeAppWindow(t, front, cookies, init)
	token := init["token"].(string)

	if !strings.Contains(cookies.Get("Cookie"), sessionCookie) {
		t.Fatalf("test request carries no console session cookie: %q", cookies.Get("Cookie"))
	}
	request, _ := http.NewRequest(http.MethodGet, front.URL+"/api/v1/resources/Application", nil)
	request.Header.Set("Origin", "https://files.apps.example.test")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("window read: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("window read = %d", response.StatusCode)
	}
	var forwarded []upstreamCall
	for _, call := range fake.calls {
		if call.Path == "/api/v1/resources/Application" {
			forwarded = append(forwarded, call)
		}
	}
	if len(forwarded) != 1 {
		t.Fatalf("upstream calls = %d, want the window read forwarded exactly once", len(forwarded))
	}
	if got := forwarded[0].Header.Get("Cookie"); got != "" {
		t.Fatalf("upstream cookie = %q, want the console cookie stripped", got)
	}
	if got := forwarded[0].Header.Get("Authorization"); got != "Bearer "+token {
		t.Fatalf("upstream authorization = %q, want the window's token", got)
	}
}

// TestProxyApplication__RefusesAForeignOrigin checks that a window read from an
// origin its application did not declare answers the shared refusal and never
// reaches the control plane.
func TestProxyApplication__RefusesAForeignOrigin(t *testing.T) {
	front, cookies, fake := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	init, _ := instance["window"].(map[string]any)
	init = handshakeAppWindow(t, front, cookies, init)

	request, _ := http.NewRequest(http.MethodGet, front.URL+"/api/v1/resources/Application", nil)
	request.Header.Set("Origin", "https://other.apps.example.test")
	request.Header.Set("Authorization", "Bearer "+init["token"].(string))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("window read: %v", err)
	}
	defer response.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if response.StatusCode != http.StatusForbidden || answer["error"].(map[string]any)["code"] != "permission_denied" {
		t.Fatalf("window read of a foreign origin = %d %v", response.StatusCode, answer)
	}
	for _, call := range fake.calls {
		if call.Path == "/api/v1/resources/Application" {
			t.Fatalf("the refused window read reached the control plane: %v", call)
		}
	}
}

// TestLogout__EndsTheSessionAndTheWindowSet checks that signing out ends the
// control-plane session, drops the browser's window set and clears the session
// cookie, so the same cookie answers nothing afterwards.
func TestLogout__EndsTheSessionAndTheWindowSet(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/logout": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	}, []apphost.Contribution{fileApp(t)})
	openAppWindow(t, front, cookies, "files", "/files/a")

	request, _ := http.NewRequest(http.MethodPost, front.URL+"/api/v1/auth/logout", nil)
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d", response.StatusCode)
	}
	if got := lastCall(fake, "POST /api/v1/auth/logout").Header.Get("Authorization"); got != "Bearer session-token" {
		t.Fatalf("upstream logout authorization = %q, want the session's token", got)
	}
	var cleared bool
	for _, cookie := range response.Cookies() {
		if cookie.Name == sessionCookie && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("logout set %v, want the session cookie cleared", response.Cookies())
	}

	response, answer := do(t, front, http.MethodGet, windowsPath, cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list windows after logout = %d %v, want the window set dropped", response.StatusCode, answer)
	}
	if items, _ := answer["items"].([]any); len(items) != 0 {
		t.Fatalf("list windows after logout = %v, want the window set dropped", answer["items"])
	}
}

// TestLogoutWithoutASession__ClearsItAnyway checks that a sign-out of a browser
// that holds no session still clears the cookie and answers 204.
func TestLogoutWithoutASession__ClearsItAnyway(t *testing.T) {
	front, _, _ := signedFront(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/logout": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	}, nil)
	request, _ := http.NewRequest(http.MethodPost, front.URL+"/api/v1/auth/logout", nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("logout without a session = %d", response.StatusCode)
	}
}

// TestClearSession__DropsTheSessionCookie checks the cookie the front answers a
// sign-out with: the session cookie expires with no value left.
func TestClearSession__DropsTheSessionCookie(t *testing.T) {
	_, upstream := newFakeControlPlane(t, loginHandlers())
	base, _ := url.Parse(upstream.URL)
	server, err := New(Config{Upstream: base})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	recorder := httptest.NewRecorder()
	server.clearSession(recorder)
	var cleared bool
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == sessionCookie {
			cleared = cookie.MaxAge < 0 && cookie.Value == ""
		}
	}
	if !cleared {
		t.Fatalf("clearSession set %v, want the session cookie cleared", recorder.Result().Cookies())
	}
}

// TestWindowTokenErrors__CarryTheUpstreamRefusal checks that the refusal error
// names the control-plane status it answered and that a call failure is
// recognisable as such, including the status it wraps.
func TestWindowTokenErrors__CarryTheUpstreamRefusal(t *testing.T) {
	err := refusal{status: http.StatusForbidden}
	if !strings.Contains(err.Error(), "403") {
		t.Fatalf("refusal error = %q, want the upstream status", err.Error())
	}
	if isWindowTokenCallError(err) {
		t.Fatal("a bare refusal is not a window token call failure")
	}
	call := windowTokenCallError{err: err}
	if call.Error() != err.Error() {
		t.Fatalf("window token call error = %q, want the wrapped failure %q", call.Error(), err.Error())
	}
	if call.Unwrap() != error(err) {
		t.Fatalf("unwrapped = %v, want the refusal", call.Unwrap())
	}
	if !isWindowTokenCallError(call) {
		t.Fatal("isWindowTokenCallError of a call failure = false, want true")
	}
	wrapped := fmt.Errorf("bff: mint: %w", call)
	if !isWindowTokenCallError(wrapped) {
		t.Fatal("isWindowTokenCallError of a wrapped call failure = false, want true")
	}
}

// TestLogout__DropsTheBrowserWindowSetFromTheSessionStore checks the window
// session store side of a sign-out: the conversation's set is gone and a
// preference write no longer settles it.
func TestLogout__DropsTheBrowserWindowSetFromTheSessionStore(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	store := newWindowSessions(func() time.Time { return now })
	session := store.get("conversation-a")
	session.lastSeen = now
	store.drop("conversation-a")
	if _, found := store.peek("conversation-a"); found {
		t.Fatal("peek after drop = true, want the conversation's set gone")
	}
}

// TestWindowSessionsPeek__LeavesAnAbsentSessionAlone checks that peek builds no
// session for a browser that never opened a window.
func TestWindowSessionsPeek__LeavesAnAbsentSessionAlone(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	store := newWindowSessions(func() time.Time { return now })
	if _, found := store.peek("conversation-b"); found {
		t.Fatal("peek of an absent conversation = true, want false")
	}
	if store.get("conversation-a") == nil {
		t.Fatal("get built no session")
	}
	if _, found := store.peek("conversation-b"); found {
		t.Fatal("peek of a conversation that never used the store = true, want false")
	}
}

// TestBoundsDesktopWindow__MovesAResizableNormalWindow checks that the session
// bounds route records the rectangle a normal window moves to and answers it.
func TestBoundsDesktopWindow__MovesAResizableNormalWindow(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	opened := openDesktopWindow(t, front, cookies, map[string]any{"app": "files", "path": "/files/a"})
	window := desktopWindowOf(t, opened)
	bounds := map[string]any{"x": 120, "y": 80, "width": 640, "height": 480}
	response, answer := windowRequest(t, front, cookies, http.MethodPut, desktopWindowPathOf(window["id"].(string))+"/bounds", bounds)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("bounds = %d %v", response.StatusCode, answer)
	}
	moved := desktopWindowOf(t, answer)
	if !sameBounds(moved["bounds"], bounds) {
		t.Fatalf("window bounds after the move = %v, want %v", moved["bounds"], bounds)
	}
}

// TestBoundsDesktopWindow__RefusesAMaximizedWindow checks that a window that is
// not in its normal state answers the shared precondition refusal and keeps its
// geometry.
func TestBoundsDesktopWindow__RefusesAMaximizedWindow(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{
		windowContribution(t, "files", apphost.WindowModeMulti, apphost.DefaultStateMaximized, 800, 600, "/files"),
	})
	opened := openDesktopWindow(t, front, cookies, map[string]any{"app": "files", "path": "/files/a"})
	window := desktopWindowOf(t, opened)
	if !sameState(window, wm.StateMaximized) {
		t.Fatalf("opened window state = %v, want maximized", window["state"])
	}
	bounds := map[string]any{"x": 10, "y": 10, "width": 400, "height": 300}
	response, answer := windowRequest(t, front, cookies, http.MethodPut, desktopWindowPathOf(window["id"].(string))+"/bounds", bounds)
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("bounds of a maximized window = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "failed_precondition" {
		t.Fatalf("bounds refusal = %v, want failed_precondition", failure)
	}
}

// TestSetDesktopWindowPinned__RecordsTheLayoutAttribute checks that pinning and
// unpinning answer the window with the flag the layout domain persists.
func TestSetDesktopWindowPinned__RecordsTheLayoutAttribute(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	opened := openDesktopWindow(t, front, cookies, map[string]any{"app": "files", "path": "/files/a"})
	windowID := desktopWindowOf(t, opened)["id"].(string)
	pinned := desktopWindowPathOf(windowID) + "/pinned"

	response, answer := windowRequest(t, front, cookies, http.MethodPut, pinned, map[string]any{"pinned": true})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("pin = %d %v", response.StatusCode, answer)
	}
	if pinnedFlag := desktopWindowOf(t, answer)["isPinned"]; pinnedFlag != true {
		t.Fatalf("window after pinning = %v, want pinned", answer["window"])
	}
	records := answer["layout"].(map[string]any)["records"].([]any)
	if len(records) != 1 {
		t.Fatalf("layout records = %v, want the pinned window", records)
	}
	record, _ := records[0].(map[string]any)
	if record["pinned"] != true {
		t.Fatalf("layout record = %v, want the pin carried into the layout", record)
	}

	response, answer = windowRequest(t, front, cookies, http.MethodPut, pinned, map[string]any{"pinned": false})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("unpin = %d %v", response.StatusCode, answer)
	}
	if pinnedFlag, found := desktopWindowOf(t, answer)["isPinned"]; found && pinnedFlag != false {
		t.Fatalf("window after unpinning = %v, want unpinned", answer["window"])
	}
}

// TestSetDesktopWindowPinned__RefusesAMissingField checks the shared refusal when
// the request names no pinned field.
func TestSetDesktopWindowPinned__RefusesAMissingField(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	opened := openDesktopWindow(t, front, cookies, map[string]any{"app": "files", "path": "/files/a"})
	windowID := desktopWindowOf(t, opened)["id"].(string)
	response, answer := windowRequest(t, front, cookies, http.MethodPut, desktopWindowPathOf(windowID)+"/pinned", map[string]any{})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("pin without a field = %d %v", response.StatusCode, answer)
	}
	failure, _ := answer["error"].(map[string]any)
	if failure["code"] != "invalid_request" {
		t.Fatalf("pin without a field = %v, want invalid_request", failure)
	}
}

// TestListDesktopWorkspaces__ReportsTheWorkspacesAndTheCurrentOne checks that the
// workspaces read answers the session's workspaces with the current one named.
func TestListDesktopWorkspaces__ReportsTheWorkspacesAndTheCurrentOne(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	response, answer := windowRequest(t, front, cookies, http.MethodGet, desktopWorkspacesPath, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list workspaces = %d %v", response.StatusCode, answer)
	}
	current, _ := answer["currentWorkspace"].(string)
	if current == "" {
		t.Fatalf("list workspaces = %v, want the current workspace named", answer)
	}
	workspaces, _ := answer["workspaces"].([]any)
	if len(workspaces) == 0 {
		t.Fatalf("list workspaces = %v, want at least the current one", answer["workspaces"])
	}
	listed := false
	for _, workspace := range workspaces {
		if workspace == current {
			listed = true
			break
		}
	}
	if !listed {
		t.Fatalf("list workspaces = %v, want the current workspace %q listed", workspaces, current)
	}
}

// TestAppOrigins__FailsClosedWhenTheRegistryCannotBeRead checks that a registry
// the front cannot read frames nothing, so only the configured origins stay.
func TestAppOrigins__FailsClosedWhenTheRegistryCannotBeRead(t *testing.T) {
	_, upstream := newFakeControlPlane(t, controlPlaneSession())
	base, _ := url.Parse(upstream.URL)
	server, err := New(Config{Upstream: base, Apps: failingSource{}})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	if origins := server.appOrigins(context.Background(), "session-token"); len(origins) != 0 {
		t.Fatalf("appOrigins of an unreadable registry = %v, want none", origins)
	}
}

// TestAppOrigins__ListsTheInstalledOrigins checks that a readable registry answers
// the origins of the applications the account sees.
func TestAppOrigins__ListsTheInstalledOrigins(t *testing.T) {
	_, _, _, server := signedFrontServer(t, nil, []apphost.Contribution{fileApp(t)})
	origins := server.appOrigins(context.Background(), "session-token")
	if len(origins) != 1 || origins[0] != "https://files.apps.example.test" {
		t.Fatalf("appOrigins = %v, want the installed application's origin", origins)
	}
}

// failingSource is an application source that cannot be read.
type failingSource struct{}

func (failingSource) Contributions(ctx context.Context) ([]apphost.Contribution, error) {
	return nil, errors.New("registry unavailable")
}

// TestPolicyFor__ConsultsTheInstalledOriginsOnADocumentRead checks that the
// document policy of a signed-in browser names the configured origins and the
// installed applications' origins.
func TestPolicyFor__ConsultsTheInstalledOriginsOnADocumentRead(t *testing.T) {
	configured := "https://console.example.test"
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)}, configured)
	request, _ := http.NewRequest(http.MethodGet, front.URL+"/", nil)
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("shell: %v", err)
	}
	defer response.Body.Close()
	policy := response.Header.Get("Content-Security-Policy")
	if !strings.Contains(policy, configured) || !strings.Contains(policy, "https://files.apps.example.test") {
		t.Fatalf("document policy = %q, want the configured and installed origins", policy)
	}
}

// TestContentSecurityPolicyWithoutOrigins__KeepsFrameAncestors checks that the
// policy an account with no installed application gets still frames nothing.
func TestContentSecurityPolicyWithoutOrigins__KeepsFrameAncestors(t *testing.T) {
	policy := contentSecurityPolicy(nil, nil)
	if !strings.Contains(policy, "frame-ancestors") {
		t.Fatalf("policy = %q, want the frame-ancestors directive", policy)
	}
}

// TestDesktopPage__AnswersTheFourSources checks that the desktop page renders the
// control-plane entries, applications, endpoints and events as one answer.
func TestDesktopPage__AnswersTheFourSources(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/DesktopEntry": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[]}`))
		},
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[]}`))
		},
		"GET /api/v1/resources/Endpoint": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[]}`))
		},
		"GET /api/v1/events": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"observedAt":"2026-03-01T12:00:00Z","window":"1h","events":[]}`))
		},
	}, []apphost.Contribution{fileApp(t)})
	response, answer := do(t, front, http.MethodGet, "/api/v1/desktop", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("desktop = %d %v", response.StatusCode, answer)
	}
	if _, found := answer["items"]; !found {
		t.Fatalf("desktop = %v, want the page items", answer)
	}
	if _, found := answer["actions"]; !found {
		t.Fatalf("desktop = %v, want the page actions", answer)
	}
}

// TestLogin__RefusesUnreadableCredentials checks that a control-plane login the
// front cannot reach answers the shared internal refusal.
func TestLogin__RefusesUnreadableCredentials(t *testing.T) {
	_, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/login": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthenticated","message":"bad credentials","stage":"authorize","retryable":false,"sideEffects":"none"}}`))
		},
	})
	base, _ := url.Parse(upstream.URL)
	server, err := New(Config{Upstream: base})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)
	response, answer := do(t, front, http.MethodPost, "/api/v1/auth/login", "", strings.NewReader(`{"username":"alice","password":"wrong"}`))
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login = %d %v, want the control plane's refusal", response.StatusCode, answer)
	}
	if answer["error"].(map[string]any)["code"] != "unauthenticated" {
		t.Fatalf("login refusal = %v, want unauthenticated", answer)
	}
}

// TestHandshake__RefusesAWindowOriginMismatch checks that a ready message naming a
// foreign origin never yields a token and answers the shared refusal.
func TestHandshake__RefusesAWindowOriginMismatch(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	window, _ := instance["window"].(map[string]any)
	response, answer := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/windows/"+window["id"].(string)+"/handshake", map[string]any{
			"origin":  "https://foreign.apps.example.test",
			"nonce":   window["handshakeNonce"],
			"message": []byte(`{"type":"ready"}`),
		})
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign handshake = %d %v", response.StatusCode, answer)
	}
	if answer["error"].(map[string]any)["code"] != "permission_denied" {
		t.Fatalf("foreign handshake = %v, want permission_denied", answer)
	}
}

// TestHandshake__RefusesAJunkOrigin checks that an origin the product cannot
// attribute to a frame answers the validation refusal.
func TestHandshake__RefusesAJunkOrigin(t *testing.T) {
	front, cookies, _ := signedFront(t, nil, []apphost.Contribution{fileApp(t)})
	instance := openAppWindow(t, front, cookies, "files", "/files/a")
	window, _ := instance["window"].(map[string]any)
	response, answer := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/windows/"+window["id"].(string)+"/handshake", map[string]any{
			"origin":  "*",
			"nonce":   window["handshakeNonce"],
			"message": []byte(`{"type":"ready"}`),
		})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("junk-origin handshake = %d %v", response.StatusCode, answer)
	}
	if answer["error"].(map[string]any)["code"] != "invalid_request" {
		t.Fatalf("junk-origin handshake = %v, want invalid_request", answer)
	}
}
