// Package kosdtc151 verifies KOSD-TC-151: a window application runs on its own
// origin, only the console may frame it, the console session cookie is not an
// application credential, a console read from the application's origin is
// refused, and the frame sandbox withholds top navigation (KOSD-AC-71,
// KOSD-F-18, KOSD-C-75).
//
// The browser half — reading the parent document and trying a top-level
// navigation from inside the frame — is covered beside this file by the shell
// case. This half proves the origin, credential, framing and sandbox decisions
// the front makes for that frame.
package kosdtc151

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/appwindow"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	mediaApp = "media"
	version  = "1.0.0"
)

var mediaDigest = "sha256:" + strings.Repeat("1", 64)

// TestKOSDTC151OriginIsolationAndCredentialBoundary is the case KOSD-TC-151
// describes.
func TestKOSDTC151OriginIsolationAndCredentialBoundary(t *testing.T) {
	world := appwindow.Start(t)
	files := apphost.NewMemoryAssets()
	if err := files.Publish("media-ext", version, mediaDigest, map[string][]byte{
		"index.html": []byte("<html>media</html>"),
		"app.css":    []byte("body{color:red}"),
	}); err != nil {
		t.Fatalf("publish media: %v", err)
	}
	desktop := world.Front(t, front.Options{Assets: files},
		appwindow.Contribution(t, appwindow.Manifest(mediaApp, version, ""), mediaDigest),
	)

	_, frame, opened := appwindow.Open(t, desktop, mediaApp)
	consoleOrigin := appwindow.OriginOf(t, desktop.Server.URL)
	applicationOrigin := appwindow.OriginOf(t, frame)
	if applicationOrigin == consoleOrigin {
		t.Fatalf("application origin = %q, want an origin other than the console's", applicationOrigin)
	}

	// The frame is created with a sandbox that allows scripts and the frame's own
	// storage but withholds top navigation.
	sandbox, _ := opened.Decoded["sandbox"].(string)
	if sandbox != apphost.FrameSandbox || strings.Contains(sandbox, "allow-top-navigation") ||
		strings.Contains(sandbox, "allow-popups") {
		t.Fatalf("sandbox = %q, want %q without top navigation", sandbox, apphost.FrameSandbox)
	}

	// The document may only be framed by the console, never by itself or a
	// wildcard.
	document := appwindow.Do(t, desktop, "GET", frame, appwindow.Request{Host: appwindow.HostOf(t, frame)})
	if document.Status != 200 || document.Body != "<html>media</html>" {
		t.Fatalf("document = %d %q, want it served", document.Status, document.Body)
	}
	policy := document.Header.Get("Content-Security-Policy")
	if !strings.Contains(policy, "frame-ancestors "+consoleOrigin) || strings.Contains(policy, "frame-ancestors *") ||
		strings.Contains(policy, "frame-ancestors 'self'") {
		t.Fatalf("policy = %q, want only the console as frame ancestor", policy)
	}

	// The console session cookie is host-only and is not an application
	// credential: presenting it to the application origin's asset route still
	// leaves the subresource refused.
	loginCookies := appwindow.LoginCookies(t, desktop, appwindow.OwnerName, appwindow.OwnerPassword)
	session, found := appwindow.CookieByName(loginCookies, "kos_bff_session")
	if !found || session.Domain != "" || !session.HttpOnly || session.Path != "/" || session.Value == "" {
		t.Fatalf("console session cookie = %+v, want an HttpOnly, host-only cookie scoped to the console", session)
	}
	subresource := appwindow.Subresource(t, frame, "app.css")
	served := appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{
		Host: appwindow.HostOf(t, frame), Cookies: []*http.Cookie{session},
	})
	if served.Status != 403 || strings.Contains(served.Body, "body{color:red}") {
		t.Fatalf("subresource with the console cookie = %d %q, want the console cookie to authorise nothing", served.Status, served.Body)
	}

	// A console read from the application's origin, without the console cookie,
	// is unauthenticated and never answers with a wildcard source.
	read := appwindow.Do(t, desktop, "GET", "/api/v1/desktop", appwindow.Request{
		Host: appwindow.HostOf(t, desktop.Server.URL), Origin: applicationOrigin,
	})
	if read.Status != http.StatusUnauthorized || read.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("console read from the application origin = %d %q headers %v, want an unauthenticated refusal without a cross-origin grant",
			read.Status, read.Body, read.Header)
	}

	// A foreign origin gets no cross-origin permission from the console either.
	preflight := appwindow.Do(t, desktop, http.MethodOptions, "/api/v1/resources/Application", appwindow.Request{
		Host: appwindow.HostOf(t, desktop.Server.URL), Origin: "https://evil.example.test",
	})
	if preflight.Status == http.StatusNoContent || preflight.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign preflight = %d headers %v, want no cross-origin permission", preflight.Status, preflight.Header)
	}

	// No console route hands an application the cluster credentials: without the
	// console session every read is unauthenticated and carries no kubeconfig,
	// service-account token or secret.
	for _, path := range []string{"/api/v1/kubeconfig", "/api/v1/resources/Secret", "/api/v1/serviceaccounts"} {
		answer := appwindow.Do(t, desktop, "GET", path, appwindow.Request{
			Host: appwindow.HostOf(t, desktop.Server.URL), Origin: applicationOrigin,
		})
		if answer.Status == http.StatusOK {
			t.Fatalf("%s = %d %q, want no credential read from the application origin", path, answer.Status, answer.Body)
		}
		for _, forbidden := range []string{"client-certificate-data", "client-key-data", "kubeconfig", `"token"`} {
			if strings.Contains(answer.Body, forbidden) {
				t.Fatalf("%s answered %q, want no cluster credential", path, answer.Body)
			}
		}
	}
	// The browser half mounts the frame the front handed out and reads the
	// origin, sandbox and policy conditions the browser enforces for it.
	appwindow.RunShell(t, "KOSD-TC-151", desktop, "", "", map[string]any{
		"media": mediaApp,
	})
}
