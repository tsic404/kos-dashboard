// Package dashtc168 verifies DASH-TC-168 from the control-plane side: the
// application list and the launcher carry only the contributions the account
// may start and whose component is active; a disabled component's entry is
// absent from both and from the deep-link resolver; selecting the single
// instance again focuses the one window instead of adding another
// (DASH-AC-76, DASH-C-78, DASH-C-30, KOSD-C-28).
package dashtc168

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
	"github.com/tsic404/kos-dashboard/tests/acceptance/scaffold"
)

const (
	// mediaID is the application the account may start; it is a single
	// instance.
	mediaID = "media"
	// playerID is the installed application whose component is disabled.
	playerID = "player"
)

// TestTC168LaunchEntryVisibility is the case DASH-TC-168 describes.
func TestTC168LaunchEntryVisibility(t *testing.T) {
	world := scaffold.Start(t)
	disabled := disabledContribution(t, playerID)
	desktop := front.Start(t, world.Upstream,
		front.Contribution(t, front.Manifest(mediaID, "single", "normal", 800, 600, "/media")),
		disabled)

	// The list the start menu and the search read carries only the active
	// application; the disabled component is reported as not ready instead of
	// becoming an entry (DASH-C-78, KOSD-C-28).
	apps := desktop.Call(http.MethodGet, "/api/v1/apps", nil)
	if apps.Status != http.StatusOK {
		t.Fatalf("read the applications = %d %v", apps.Status, apps.Body)
	}
	items, _ := apps.Decoded["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("applications = %v, want only the active one", items)
	}
	if id := applicationID(t, items[0]); id != mediaID {
		t.Fatalf("applications = %v, want %s", items, mediaID)
	}
	if !refused(t, apps, playerID) {
		t.Fatalf("notReady = %v, want %s named with its reason", apps.Decoded["notReady"], playerID)
	}

	launcher := desktop.Call(http.MethodGet, "/api/v1/launcher", nil)
	if launcher.Status != http.StatusOK {
		t.Fatalf("read the launcher = %d %v", launcher.Status, launcher.Body)
	}
	if list := stringList(t, launcher.Decoded["applications"]); len(list) != 1 || list[0] != mediaID {
		t.Fatalf("launcher applications = %v, want only %s", list, mediaID)
	}

	// The disabled application has no entry and no deep link: nothing can
	// launch it (DASH-C-78).
	resolved := desktop.Call(http.MethodGet, "/api/v1/deep-links?path=%2Fplayer%2Fx", nil)
	if resolved.Status != http.StatusNotFound {
		t.Fatalf("deep link of the disabled application = %d %v, want 404", resolved.Status, resolved.Body)
	}

	// Selecting the single instance again focuses the one window instead of
	// adding a second (DASH-C-78, DASH-C-74).
	first := openWindow(t, desktop, map[string]any{"app": mediaID, "path": "/media/a"})
	second := openWindow(t, desktop, map[string]any{"app": mediaID, "path": "/media/a"})
	if first["id"] != second["id"] {
		t.Fatalf("single instance opened two windows: %v / %v", first["id"], second["id"])
	}
	if second["isFocused"] != true {
		t.Fatalf("second selection = %+v, want the existing window in front", second)
	}
	session := desktop.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if session.Status != http.StatusOK {
		t.Fatalf("read the session = %d %v", session.Status, session.Body)
	}
	if windows := front.Windows(session); len(windows) != 1 {
		t.Fatalf("session windows = %+v, want one instance", windows)
	}
}

// disabledContribution renders one valid application manifest whose component
// phase withdrew its contributions.
func disabledContribution(t *testing.T, id string) apphost.Contribution {
	t.Helper()
	manifest, err := json.Marshal(front.Manifest(id, "single", "normal", 800, 600, "/player"))
	if err != nil {
		t.Fatalf("encode the manifest: %v", err)
	}
	return apphost.Contribution{
		Extension: id + "-ext", Component: id, Phase: apphost.PhaseDisabled,
		Digest:   "sha256:" + strings.Repeat("4", 64),
		Manifest: manifest,
	}
}

// openWindow opens one window and answers its session window.
func openWindow(t *testing.T, desktop *front.Front, body map[string]any) map[string]any {
	t.Helper()
	answer := desktop.CallJSON(http.MethodPost, "/api/v1/desktop/windows", body)
	if answer.Status != http.StatusAccepted {
		t.Fatalf("open window %v = %d %v", body, answer.Status, answer.Body)
	}
	return front.Window(t, answer)
}

// applicationID reads one application entry's identity.
func applicationID(t *testing.T, entry any) string {
	t.Helper()
	record, _ := entry.(map[string]any)
	id, _ := record["id"].(string)
	return id
}

// refused reports whether one notReady entry names the application.
func refused(t *testing.T, answer front.Answer, id string) bool {
	t.Helper()
	entries, _ := answer.Decoded["notReady"].([]any)
	for _, entry := range entries {
		record, _ := entry.(map[string]any)
		if record["component"] == id || record["application"] == id {
			return true
		}
	}
	return false
}

// stringList reads one decoded string array.
func stringList(t *testing.T, value any) []string {
	t.Helper()
	items, _ := value.([]any)
	list := make([]string, 0, len(items))
	for _, item := range items {
		text, _ := item.(string)
		list = append(list, text)
	}
	return list
}
