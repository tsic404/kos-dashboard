// Package kosdtc160 verifies KOSD-TC-160: an application entry that shares the
// console origin is refused, a loaded application still runs on an origin other
// than the console's, and the console session cookie is neither sent to nor
// usable from the application origin (KOSD-AC-71, KOSD-F-18,
// KOSD-C-75).
//
// This is the negative case the dashboard scope assigns to this repository. The
// browser half — reading the console document from inside the frame — is
// covered beside this file by the shell case; this half proves the declaration,
// origin, cookie scope and credential decisions that make the read impossible.
package kosdtc160

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/appwindow"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	consoleOrigin = "https://console.example.test"
	sharedApp     = "shared"
	mediaApp      = "media"
	version       = "1.0.0"
)

var mediaDigest = "sha256:" + strings.Repeat("1", 64)

// TestKOSDTC160SharedOriginIsRefused is the case KOSD-TC-160 describes.
func TestKOSDTC160SharedOriginIsRefused(t *testing.T) {
	world := appwindow.Start(t)
	files := apphost.NewMemoryAssets()
	if err := files.Publish("media-ext", version, mediaDigest, map[string][]byte{
		"index.html": []byte("<html>media</html>"),
		"app.css":    []byte("body{color:red}"),
	}); err != nil {
		t.Fatalf("publish media: %v", err)
	}

	// The shared application declares the console origin as its entry, which
	// KOSD-F-18 forbids.
	shared := appwindow.Manifest(sharedApp, version, consoleOrigin)
	desktop := world.Front(t, front.Options{Assets: files, ConsoleOrigin: consoleOrigin},
		appwindow.Contribution(t, shared, mediaDigest),
		appwindow.Contribution(t, appwindow.Manifest(mediaApp, version, ""), mediaDigest),
	)

	// The same-origin entry is refused at load time, while the independent
	// application still lists.
	listed := desktop.Call(http.MethodGet, "/api/v1/apps", nil)
	if listed.Status != http.StatusOK {
		t.Fatalf("applications = %d %v", listed.Status, listed.Body)
	}
	items, _ := listed.Decoded["items"].([]any)
	foundMedia := false
	for _, item := range items {
		entry, _ := item.(map[string]any)
		if entry["id"] == mediaApp {
			foundMedia = true
		}
		if entry["id"] == sharedApp {
			t.Fatalf("the shared-origin application is listed: %v", entry)
		}
	}
	if !foundMedia {
		t.Fatalf("applications = %v, want the independent application listed", listed.Body)
	}
	refusals, _ := listed.Decoded["notReady"].([]any)
	foundRefusal := false
	for _, item := range refusals {
		refusal, _ := item.(map[string]any)
		reason, _ := refusal["reason"].(string)
		if refusal["app"] == sharedApp && strings.Contains(reason, "console origin") {
			foundRefusal = true
		}
	}
	if !foundRefusal {
		t.Fatalf("refusals = %v, want the shared-origin entry refused with its reason", refusals)
	}

	// The shared-origin application cannot be opened; the independent one can.
	if answer := desktop.CallJSON(http.MethodPost, "/api/v1/apps/"+sharedApp+"/windows", map[string]any{}); answer.Status != http.StatusConflict {
		t.Fatalf("open of the shared-origin application = %d %v, want %d", answer.Status, answer.Body, http.StatusConflict)
	}
	_, frame, _ := appwindow.Open(t, desktop, mediaApp)
	applicationOrigin := appwindow.OriginOf(t, frame)
	if applicationOrigin == consoleOrigin {
		t.Fatalf("application origin = %q, want an origin other than the console's", applicationOrigin)
	}
	document := appwindow.Do(t, desktop, "GET", frame, appwindow.Request{Host: appwindow.HostOf(t, frame)})
	if document.Status != 200 || document.Body != "<html>media</html>" {
		t.Fatalf("application document = %d %q, want it served", document.Status, document.Body)
	}
	if policy := document.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors "+consoleOrigin) {
		t.Fatalf("policy = %q, want only the console allowed to frame the application", policy)
	}

	// The console cookie is host-only: a browser sends it to the console host and
	// never to the application's origin. Even presented at the application origin
	// it authorises no asset.
	loginCookies, loginSetCookies := appwindow.Login(t, desktop, appwindow.OwnerName, appwindow.OwnerPassword)
	session, found := appwindow.CookieByName(loginCookies, "kos_bff_session")
	if !found || session.Domain != "" || !session.HttpOnly {
		t.Fatalf("console session cookie = %+v, want an HttpOnly, host-only cookie", session)
	}
	if strings.Contains(strings.ToLower(session.Domain), "apps.example.test") {
		t.Fatalf("console session cookie = %+v, want no application host in its domain", session)
	}
	subresource := appwindow.Subresource(t, frame, "app.css")
	leaked := appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{
		Host: appwindow.HostOf(t, frame), Cookies: []*http.Cookie{session},
	})
	if leaked.Status != 403 || strings.Contains(leaked.Body, "body{color:red}") {
		t.Fatalf("application subresource with the console cookie = %d %q, want no content", leaked.Status, leaked.Body)
	}

	// From the application's origin, every console read without the console
	// session is unauthenticated and carries no console identity or credential.
	for _, path := range []string{"/api/v1/auth/session", "/api/v1/desktop", "/api/v1/apps"} {
		answer := appwindow.Do(t, desktop, "GET", path, appwindow.Request{
			Host: appwindow.HostOf(t, desktop.Server.URL), Origin: applicationOrigin,
		})
		if answer.Status != http.StatusUnauthorized {
			t.Fatalf("%s from the application origin = %d %q, want %d", path, answer.Status, answer.Body, http.StatusUnauthorized)
		}
		if answer.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s granted a cross-origin source %q", path, answer.Header.Get("Access-Control-Allow-Origin"))
		}
		if strings.Contains(answer.Body, appwindow.OwnerName) || strings.Contains(answer.Body, "kubeconfig") {
			t.Fatalf("%s leaked console identity or credentials: %q", path, answer.Body)
		}
	}
	// The browser half mounts the application frame and asks the same front from
	// the application's origin, with the cookies the login actually set.
	appwindow.RunShell(t, "KOSD-TC-160", desktop, consoleOrigin, "", map[string]any{
		"media":        mediaApp,
		"sharedApp":    sharedApp,
		"loginCookies": loginSetCookies,
	})
}
