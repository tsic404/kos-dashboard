// Package kosdtc152 verifies KOSD-TC-152: a `ready` message is accepted only
// from the window's own application origin, carrying the window's nonce and a
// shape the console knows; a message from another origin, from a frame without
// the nonce, a wildcard source, or an unknown message yields no token and no
// state change, and the correct source is accepted exactly once (KOSD-AC-71,
// KOSD-C-75).
//
// The browser half — the shell ignoring a message whose `event.origin` does not
// match — is covered beside this file by the shell case. This half drives the
// console side of the same handshake over the real front and control plane.
package kosdtc152

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/appwindow"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	mediaApp        = "media"
	version         = "1.0.0"
	applicationURL  = "https://media.apps.example.test"
	foreignOrigin   = "https://evil.example.test"
	wildcardOrigin  = "*"
	unknownTypeJSON = `{"type":"alive"}`
)

var mediaDigest = "sha256:" + strings.Repeat("1", 64)

// windowState reads one window's judged state.
func windowState(t *testing.T, desktop *front.Front, id string) map[string]any {
	t.Helper()
	window, found := appwindow.WindowByID(appwindow.Windows(t, desktop), id)
	if !found {
		t.Fatalf("window %s is missing from the session", id)
	}
	return window
}

// requireNoToken asserts the refused message left no token and no state change.
func requireNoToken(t *testing.T, desktop *front.Front, world *appwindow.World, window map[string]any, message string) {
	t.Helper()
	if mints := world.Tokens.Minted(); len(mints) != 0 {
		t.Fatalf("%s minted %v, want no token", message, mints)
	}
	listed := windowState(t, desktop, appwindow.WindowID(t, window))
	if listed["state"] != "opening" || listed["hasToken"] != false {
		t.Fatalf("%s changed the window to %v, want it still opening without a token", message, listed)
	}
}

// TestKOSDTC152MessageOriginIsChecked is the case KOSD-TC-152 describes.
func TestKOSDTC152MessageOriginIsChecked(t *testing.T) {
	world := appwindow.Start(t)
	files := apphost.NewMemoryAssets()
	if err := files.Publish("media-ext", version, mediaDigest, map[string][]byte{
		"index.html": []byte("<html>media</html>"),
	}); err != nil {
		t.Fatalf("publish media: %v", err)
	}
	desktop := world.Front(t, front.Options{Assets: files},
		appwindow.Contribution(t, appwindow.Manifest(mediaApp, version, ""), mediaDigest),
	)
	window, _, _ := appwindow.Open(t, desktop, mediaApp)
	id := appwindow.WindowID(t, window)
	ready := appwindow.Ready(id)

	// A structurally valid ready from another origin is ignored.
	if answer := appwindow.Handshake(t, desktop, window, foreignOrigin, ready); answer.Status != http.StatusForbidden {
		t.Fatalf("ready from another origin = %d %v, want %d", answer.Status, answer.Body, http.StatusForbidden)
	}
	requireNoToken(t, desktop, world, window, "a message from another origin")

	// A message from the right origin without the window's nonce is ignored.
	if answer := appwindow.HandshakeAs(t, desktop, window, applicationURL, "not-this-window", ready); answer.Status != http.StatusForbidden {
		t.Fatalf("ready with another nonce = %d %v, want %d", answer.Status, answer.Body, http.StatusForbidden)
	}
	requireNoToken(t, desktop, world, window, "a message without the nonce")

	// A wildcard source never identifies a frame.
	if answer := appwindow.Handshake(t, desktop, window, wildcardOrigin, ready); answer.Status != http.StatusBadRequest {
		t.Fatalf("ready from a wildcard origin = %d %v, want %d", answer.Status, answer.Body, http.StatusBadRequest)
	}
	requireNoToken(t, desktop, world, window, "a wildcard source")

	// An unknown message type and an unknown field both leave the window alone.
	for _, message := range []string{unknownTypeJSON, `{"type":"ready","extra":"ignored"}`} {
		if answer := appwindow.Handshake(t, desktop, window, applicationURL, message); answer.Status != http.StatusBadRequest {
			t.Fatalf("unknown message %s = %d %v, want %d", message, answer.Status, answer.Body, http.StatusBadRequest)
		}
		requireNoToken(t, desktop, world, window, "an unknown message")
	}

	// A ready that names another instance is not this window's handshake.
	if answer := appwindow.Handshake(t, desktop, window, applicationURL, appwindow.Ready("another-window")); answer.Status != http.StatusForbidden {
		t.Fatalf("ready naming another instance = %d %v, want %d", answer.Status, answer.Body, http.StatusForbidden)
	}
	requireNoToken(t, desktop, world, window, "a ready naming another instance")

	// The correct source is accepted and receives the token exactly once.
	accepted := appwindow.Handshake(t, desktop, window, applicationURL, ready)
	if accepted.Status != http.StatusOK {
		t.Fatalf("ready from the application origin = %d %v, want %d", accepted.Status, accepted.Body, http.StatusOK)
	}
	init := accepted.Decoded
	if init["type"] != "init" || init["token"] != "window-token-1" || init["theme"] != "system" || init["expiresAt"] == nil {
		t.Fatalf("init = %v, want the token, theme and expiry", init)
	}
	mints := world.Tokens.Minted()
	if len(mints) != 1 || mints[0].Origin != applicationURL || mints[0].WindowID != id || mints[0].Application != mediaApp {
		t.Fatalf("mints = %v, want one mint bound to this window and origin", mints)
	}
	listed := windowState(t, desktop, id)
	if listed["state"] != "normal" || listed["hasToken"] != true {
		t.Fatalf("window after the handshake = %v, want normal with a token", listed)
	}

	// A second handshake delivers no second token.
	if answer := appwindow.Handshake(t, desktop, window, applicationURL, ready); answer.Status != http.StatusForbidden {
		t.Fatalf("second handshake = %d %v, want %d", answer.Status, answer.Body, http.StatusForbidden)
	}
	if mints := world.Tokens.Minted(); len(mints) != 1 {
		t.Fatalf("mints after the second handshake = %v, want exactly one", mints)
	}
	// The browser half drives the shell's message listener over the same front,
	// so the state it reads back is the front's.
	appwindow.RunShell(t, "KOSD-TC-152", desktop, "", "", map[string]any{
		"media":         mediaApp,
		"foreignOrigin": foreignOrigin,
	})
}
