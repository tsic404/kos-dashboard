// Package kosdtc144 verifies KOSD-TC-144: an asset answer whose signature does
// not match the address, or whose expiry has passed, is refused instead of
// loading, the front never falls back to unsigned bytes, and another installed
// application keeps loading (KOSD-AC-68, KOSD-C-73).
//
// The case runs the real front over the acceptance control plane and asks it for
// the signed addresses it hands a window. The browser half of the criterion —
// the error window — is covered beside this file by the shell case; this half
// proves the asset answer that makes it unavoidable.
package kosdtc144

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/appwindow"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	mediaApp = "media"
	notesApp = "notes"
	version  = "1.0.0"
)

var (
	mediaDigest = "sha256:" + strings.Repeat("1", 64)
	notesDigest = "sha256:" + strings.Repeat("2", 64)
)

// assets holds the two installed applications' documents.
func assets(t *testing.T) *apphost.MemoryAssets {
	t.Helper()
	files := apphost.NewMemoryAssets()
	if err := files.Publish("media-ext", version, mediaDigest, map[string][]byte{
		"index.html": []byte("<html>media-v1</html>"),
	}); err != nil {
		t.Fatalf("publish media: %v", err)
	}
	if err := files.Publish("notes-ext", version, notesDigest, map[string][]byte{
		"index.html": []byte("<html>notes</html>"),
	}); err != nil {
		t.Fatalf("publish notes: %v", err)
	}
	return files
}

// withQuery replaces one parameter of an address.
func withQuery(t *testing.T, address, name, value string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatalf("parse %q: %v", address, err)
	}
	query := parsed.Query()
	query.Set(name, value)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// withoutQuery drops the signature an address carries.
func withoutQuery(t *testing.T, address string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatalf("parse %q: %v", address, err)
	}
	parsed.RawQuery = ""
	return parsed.String()
}

// TestKOSDTC144UnsignedOrExpiredAssetDoesNotLoad is the case KOSD-TC-144
// describes.
func TestKOSDTC144UnsignedOrExpiredAssetDoesNotLoad(t *testing.T) {
	world := appwindow.Start(t)
	desktop := world.Front(t, front.Options{Assets: assets(t)},
		appwindow.Contribution(t, appwindow.Manifest(mediaApp, version, ""), mediaDigest),
		appwindow.Contribution(t, appwindow.Manifest(notesApp, version, ""), notesDigest),
	)

	window, frame, _ := appwindow.Open(t, desktop, mediaApp)
	host := appwindow.HostOf(t, frame)

	// A signature that does not match the address is refused; the answer carries
	// no document and no unsigned fallback.
	forged := withQuery(t, frame, "kos-sig", "forged")
	served := appwindow.Do(t, desktop, "GET", forged, appwindow.Request{Host: host})
	if served.Status != 403 || strings.Contains(served.Body, "media-v1") {
		t.Fatalf("forged signature = %d %q, want a refusal without the document", served.Status, served.Body)
	}

	// A signature bound to another digest is just as unusable as a forged one.
	otherDigest := strings.Replace(frame, mediaDigest, notesDigest, 1)
	if served := appwindow.Do(t, desktop, "GET", otherDigest, appwindow.Request{Host: host}); served.Status != 403 ||
		strings.Contains(served.Body, "media-v1") {
		t.Fatalf("address naming another digest = %d %q, want a refusal", served.Status, served.Body)
	}

	// Dropping the query is not a downgrade path: a relative address without a
	// grant is refused too.
	unsigned := withoutQuery(t, frame)
	if served := appwindow.Do(t, desktop, "GET", unsigned, appwindow.Request{Host: host}); served.Status != 403 ||
		strings.Contains(served.Body, "media-v1") {
		t.Fatalf("unsigned address = %d %q, want a refusal without content", served.Status, served.Body)
	}

	// The window itself did not load: no handshake ran, so the shell has the
	// failed frame to report as an error window.
	listed, found := appwindow.WindowByID(appwindow.Windows(t, desktop), appwindow.WindowID(t, window))
	if !found || listed["state"] != "opening" || listed["hasToken"] != false {
		t.Fatalf("window after the refused document = %v, want it still opening without a token", listed)
	}

	// Another installed application is unaffected.
	_, notesFrame, _ := appwindow.Open(t, desktop, notesApp)
	if served := appwindow.Do(t, desktop, "GET", notesFrame, appwindow.Request{Host: appwindow.HostOf(t, notesFrame)}); served.Status != 200 ||
		served.Body != "<html>notes</html>" {
		t.Fatalf("other application = %d %q, want it served", served.Status, served.Body)
	}

	// Once the signed deadline passes, the same address stops loading rather than
	// being served past its expiry.
	desktop.Clock.Advance(apphost.DefaultAssetTTL + time.Minute)
	if served := appwindow.Do(t, desktop, "GET", frame, appwindow.Request{Host: host}); served.Status != 403 ||
		strings.Contains(served.Body, "media-v1") {
		t.Fatalf("expired address = %d %q, want a refusal without content", served.Status, served.Body)
	}
	// The browser half mounts the forged address and judges the error window the
	// browser would show; the notes application keeps running beside it.
	appwindow.RunShell(t, "KOSD-TC-144", desktop, "", "", map[string]any{
		"media":  mediaApp,
		"forged": forged,
		"notes":  notesApp,
	})
}
