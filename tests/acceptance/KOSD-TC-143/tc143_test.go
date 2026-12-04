// Package kosdtc143 verifies KOSD-TC-143: the address of a window application's
// assets names the version and package digest that were installed, so an upgrade
// leaves the open window on v1 while a new window loads v2, the v1 address never
// answers with v2 bytes, and uninstalling the package makes both addresses
// unreadable (KOSD-AC-68, KOSD-C-73).
//
// The case runs the real front over the acceptance control plane. It upgrades the
// installed applications under the running front, so the old and the new window
// are the same process's sessions rather than two fixtures.
package kosdtc143

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/appwindow"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	mediaApp       = "media"
	mediaExtension = "media-ext"
	v1Version      = "1.0.0"
	v2Version      = "2.0.0"
)

var (
	v1Digest = "sha256:" + strings.Repeat("1", 64)
	v2Digest = "sha256:" + strings.Repeat("2", 64)
)

// installed is the live application source one front keeps reading: the case
// replaces it to upgrade the package while the front and its windows stay up.
type installed struct {
	mu    sync.RWMutex
	items []apphost.Contribution
}

func (i *installed) set(items ...apphost.Contribution) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.items = append([]apphost.Contribution(nil), items...)
}

func (i *installed) Contributions(context.Context) ([]apphost.Contribution, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return append([]apphost.Contribution(nil), i.items...), nil
}

// publish lays one package version out in the asset directory the front serves.
func publish(t *testing.T, root, version, digest string, files map[string]string) {
	t.Helper()
	directory := filepath.Join(root, mediaExtension, mediaApp, version, digest)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("create %s: %v", directory, err)
	}
	for name, content := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
}

// TestKOSDTC143VersionedAddressesAndUninstall is the case KOSD-TC-143 describes.
func TestKOSDTC143VersionedAddressesAndUninstall(t *testing.T) {
	world := appwindow.Start(t)
	root := t.TempDir()
	publish(t, root, v1Version, v1Digest, map[string]string{"index.html": "<html>v1</html>"})
	publish(t, root, v2Version, v2Digest, map[string]string{"index.html": "<html>v2</html>"})
	assets := &apphost.DirAssets{Root: root}

	source := &installed{}
	source.set(appwindow.Contribution(t, appwindow.Manifest(mediaApp, v1Version, ""), v1Digest))
	desktop := world.Front(t, front.Options{Assets: assets, Source: source})

	// The open window loads v1 from the address that names v1's version and
	// digest.
	v1Open := appwindow.OpenDesktop(t, desktop, mediaApp)
	v1Window, v1Frame := appwindow.Instance(t, v1Open), appwindow.Frame(t, v1Open)
	if !strings.Contains(v1Frame, "/"+mediaExtension+"/"+mediaApp+"/"+v1Version+"/"+v1Digest+"/index.html") {
		t.Fatalf("v1 frame address = %q, want the versioned v1 address", v1Frame)
	}
	served := appwindow.Do(t, desktop, "GET", v1Frame, appwindow.Request{Host: appwindow.HostOf(t, v1Frame)})
	if served.Status != 200 || served.Body != "<html>v1</html>" {
		t.Fatalf("v1 asset = %d %q, want the v1 document", served.Status, served.Body)
	}

	// The window finishes its handshake on v1, so the upgrade below is judged on
	// a running window rather than one that never loaded.
	if answer := appwindow.Handshake(t, desktop, v1Window, appwindow.OriginOf(t, v1Frame),
		appwindow.Ready(appwindow.WindowID(t, v1Window))); answer.Status != 200 {
		t.Fatalf("v1 handshake = %d %v, want the window running", answer.Status, answer.Body)
	}

	// Upgrade the package under the same front: the old window keeps running v1
	// and a new window loads v2.
	source.set(appwindow.Contribution(t, appwindow.Manifest(mediaApp, v2Version, ""), v2Digest))
	v2Open := appwindow.OpenDesktop(t, desktop, mediaApp)
	v2Window, v2Frame := appwindow.Instance(t, v2Open), appwindow.Frame(t, v2Open)
	if !strings.Contains(v2Frame, "/"+mediaExtension+"/"+mediaApp+"/"+v2Version+"/"+v2Digest+"/index.html") {
		t.Fatalf("v2 frame address = %q, want the versioned v2 address", v2Frame)
	}

	old, found := appwindow.WindowByID(appwindow.Windows(t, desktop), appwindow.WindowID(t, v1Window))
	if !found || old["state"] != "normal" {
		t.Fatalf("v1 window after the upgrade = %v, want the still-running window", old)
	}
	if served := appwindow.Do(t, desktop, "GET", v1Frame, appwindow.Request{Host: appwindow.HostOf(t, v1Frame)}); served.Status != 200 || served.Body != "<html>v1</html>" {
		t.Fatalf("v1 asset after the upgrade = %d %q, want v1 kept", served.Status, served.Body)
	}
	v2Served := appwindow.Do(t, desktop, "GET", v2Frame, appwindow.Request{Host: appwindow.HostOf(t, v2Frame)})
	if v2Served.Status != 200 || v2Served.Body != "<html>v2</html>" {
		t.Fatalf("v2 asset = %d %q, want the v2 document", v2Served.Status, v2Served.Body)
	}
	if strings.Contains(v2Served.Body, "v1") {
		t.Fatalf("v2 address answered v1 content: %q", v2Served.Body)
	}

	// Uninstalling the package removes the unpacked assets; both addresses stop
	// answering instead of serving anything else.
	if err := os.RemoveAll(filepath.Join(root, mediaExtension)); err != nil {
		t.Fatalf("remove the package: %v", err)
	}
	source.set()
	for _, address := range []string{v1Frame, v2Frame} {
		served := appwindow.Do(t, desktop, "GET", address, appwindow.Request{Host: appwindow.HostOf(t, address)})
		if served.Status != 404 {
			t.Fatalf("asset after uninstall = %d %q, want %d", served.Status, served.Body, 404)
		}
	}
	for _, window := range appwindow.Windows(t, desktop) {
		if window["id"] == v1Window["id"] || window["id"] == v2Window["id"] {
			if window["state"] != "error" {
				t.Fatalf("window after uninstall = %v, want the error state", window)
			}
		}
	}
	// The browser half mounts the two answers the front handed out and reads the
	// same post-uninstall session.
	appwindow.RunShell(t, "KOSD-TC-143", desktop, "", "", map[string]any{
		"v1": v1Open.Decoded,
		"v2": v2Open.Decoded,
	})
}
