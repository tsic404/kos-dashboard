// Package kosdtc178 verifies KOSD-TC-178: a document's subresource credential is
// bound to the extension, application, version and digest it was signed for, so
// a credential from another digest or another application, an expired one, a
// tampered one and a missing one all leave the subresource unreadable, while the
// valid credential serves it and the rest of the application and other
// applications keep working (KOSD-AC-68, KOSD-C-73, KOSD-C-84).
//
// The case asks the real front for the signed entry document, keeps the narrow
// credential it leaves, and makes the five requests against the same
// subresource. The browser half is covered beside this file by the shell case.
package kosdtc178

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/appwindow"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	mediaApp   = "media"
	notesApp   = "notes"
	v1Version  = "1.0.0"
	v2Version  = "2.0.0"
	stylesheet = "app.css"
)

var (
	v1Digest    = "sha256:" + strings.Repeat("1", 64)
	v2Digest    = "sha256:" + strings.Repeat("2", 64)
	notesDigest = "sha256:" + strings.Repeat("3", 64)
)

// published holds one version of the media package and the notes document.
func published(t *testing.T) *apphost.MemoryAssets {
	t.Helper()
	files := apphost.NewMemoryAssets()
	for _, version := range []struct {
		version string
		digest  string
		css     string
	}{
		{v1Version, v1Digest, "body{color:red}"},
		{v2Version, v2Digest, "body{color:blue}"},
	} {
		if err := files.Publish("media-ext", version.version, version.digest, map[string][]byte{
			"index.html": []byte("<html>" + version.version + "</html>"),
			stylesheet:   []byte(version.css),
			"app.js":     []byte("main()"),
			"icon.svg":   []byte("<svg/>"),
		}); err != nil {
			t.Fatalf("publish media %s: %v", version.version, err)
		}
	}
	if err := files.Publish("notes-ext", v1Version, notesDigest, map[string][]byte{
		"index.html": []byte("<html>notes</html>"),
		stylesheet:   []byte("body{color:green}"),
	}); err != nil {
		t.Fatalf("publish notes: %v", err)
	}
	return files
}

// entry asks for one application's signed entry document and returns its
// subresource credential.
func entry(t *testing.T, desktop *front.Front, appID string) (*http.Cookie, string) {
	t.Helper()
	_, frame, _ := appwindow.Open(t, desktop, appID)
	document := appwindow.Do(t, desktop, "GET", frame, appwindow.Request{Host: appwindow.HostOf(t, frame)})
	if document.Status != 200 {
		t.Fatalf("entry document of %s = %d %q, want it served", appID, document.Status, document.Body)
	}
	return appwindow.Grant(t, document), frame
}

// refused asserts one subresource request was refused without content.
func refused(t *testing.T, name string, answer appwindow.Answer) {
	t.Helper()
	if answer.Status != http.StatusForbidden {
		t.Fatalf("%s = %d %q, want %d", name, answer.Status, answer.Body, http.StatusForbidden)
	}
	for _, forbidden := range []string{"body{color:red}", "body{color:green}", "<svg/>", "main()"} {
		if strings.Contains(answer.Body, forbidden) {
			t.Fatalf("%s answered content %q, want none", name, answer.Body)
		}
	}
}

// TestKOSDTC178SubresourceCredentialScope is the case KOSD-TC-178 describes.
func TestKOSDTC178SubresourceCredentialScope(t *testing.T) {
	world := appwindow.Start(t)
	files := published(t)
	media := appwindow.Contribution(t, appwindow.Manifest(mediaApp, v1Version, ""), v1Digest)
	notes := appwindow.Contribution(t, appwindow.Manifest(notesApp, v1Version, ""), notesDigest)
	// Both fronts share the sealing key, so the v2 grant below is refused for the
	// digest it names rather than for a different key.
	key := make([]byte, 32)
	for index := range key {
		key[index] = byte(index + 1)
	}
	desktop := world.Front(t, front.Options{Assets: files, SealKey: key}, media, notes)
	clock := appwindow.ClockServer(t, desktop)

	mediaGrant, mediaFrame := entry(t, desktop, mediaApp)
	host := appwindow.HostOf(t, mediaFrame)
	subresource := appwindow.Subresource(t, mediaFrame, stylesheet)

	// The valid credential serves the subresource.
	valid := appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{
		Host: host, Cookies: []*http.Cookie{mediaGrant},
	})
	if valid.Status != 200 || valid.Body != "body{color:red}" || valid.Header.Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("valid credential = %d %q %q, want the stylesheet", valid.Status, valid.Body, valid.Header.Get("Content-Type"))
	}

	// The application's other relative assets load under the same credential.
	for name, content := range map[string]string{"app.js": "main()", "icon.svg": "<svg/>"} {
		served := appwindow.Do(t, desktop, "GET", appwindow.Subresource(t, mediaFrame, name), appwindow.Request{
			Host: host, Cookies: []*http.Cookie{mediaGrant},
		})
		if served.Status != 200 || served.Body != content {
			t.Fatalf("%s = %d %q, want %q", name, served.Status, served.Body, content)
		}
	}

	// Another application's document and subresource are unaffected.
	notesGrant, notesFrame := entry(t, desktop, notesApp)
	notesHost := appwindow.HostOf(t, notesFrame)
	notesSubresource := appwindow.Subresource(t, notesFrame, stylesheet)
	if served := appwindow.Do(t, desktop, "GET", notesSubresource, appwindow.Request{
		Host: notesHost, Cookies: []*http.Cookie{notesGrant},
	}); served.Status != 200 || served.Body != "body{color:green}" {
		t.Fatalf("other application subresource = %d %q, want it served", served.Status, served.Body)
	}

	// A credential signed for another digest does not authorise this one. The v2
	// front serves the same package version's document and leaves a v2 grant.
	v2 := appwindow.Contribution(t, appwindow.Manifest(mediaApp, v2Version, ""), v2Digest)
	otherVersion := world.Front(t, front.Options{Assets: files, SealKey: key}, v2)
	v2Grant, _ := entry(t, otherVersion, mediaApp)
	refused(t, "credential signed for another digest", appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{
		Host: host, Cookies: []*http.Cookie{v2Grant},
	}))

	// A credential from another application does not authorise this one.
	refused(t, "credential from another application", appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{
		Host: host, Cookies: []*http.Cookie{notesGrant},
	}))

	// A tampered credential does not authorise this one.
	tampered := *mediaGrant
	tampered.Value += "x"
	refused(t, "tampered credential", appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{
		Host: host, Cookies: []*http.Cookie{&tampered},
	}))

	// A missing credential does not authorise this one.
	refused(t, "missing credential", appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{Host: host}))

	// The browser half keeps the grant the entry document left and presents it
	// the way a browser would on a relative reference.
	appwindow.RunShell(t, "KOSD-TC-178", desktop, "", clock.URL, map[string]any{
		"media":          mediaApp,
		"notes":          notesApp,
		"expiredSeconds": int(apphost.DefaultAssetTTL/time.Second) + 60,
		"other": map[string]any{
			"front":  otherVersion.Server.URL,
			"cookie": otherVersion.Cookies.Get("Cookie"),
			"csrf":   otherVersion.Cookies.Get("X-CSRF-Token"),
		},
	})
	// Once the document's deadline passes, even the valid credential is refused.
	desktop.Clock.Advance(apphost.DefaultAssetTTL + time.Minute)
	refused(t, "expired credential", appwindow.Do(t, desktop, "GET", subresource, appwindow.Request{
		Host: host, Cookies: []*http.Cookie{mediaGrant},
	}))
}
