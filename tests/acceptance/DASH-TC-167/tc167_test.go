// Package dashtc167 verifies DASH-TC-167 from the control-plane side: the
// window session carries the geometry a drag or resize writes, the snap
// transition occupies the half of the viewport the shell names, the taskbar
// lists every running window of the current workspace with its state, focus
// moves between them, and a pinned application stays a layout entry rather than
// a running window (DASH-AC-75, DASH-C-74, DASH-C-77).
package dashtc167

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/dock"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
	"github.com/tsic404/kos-dashboard/tests/acceptance/scaffold"
)

const (
	// mediaID and playerID are the two installed window applications.
	mediaID  = "media"
	playerID = "player"
)

// TestTC167TaskbarAndWindowGeometry is the case DASH-TC-167 describes.
func TestTC167TaskbarAndWindowGeometry(t *testing.T) {
	world := scaffold.Start(t)
	desktop := front.Start(t, world.Upstream,
		front.Contribution(t, front.Manifest(mediaID, "multi", "normal", 700, 600, "/media")),
		front.Contribution(t, front.Manifest(playerID, "multi", "normal", 700, 600, "/player")))

	first := openWindow(t, desktop, map[string]any{"app": mediaID, "path": "/media/a"})
	second := openWindow(t, desktop, map[string]any{"app": playerID, "path": "/player/b"})
	firstID, secondID := first["id"].(string), second["id"].(string)
	if firstID == "" || secondID == "" {
		t.Fatalf("open answers carry no window identity: %v / %v", first, second)
	}

	// Both windows are on the taskbar, and the front one is the one the front
	// answered (DASH-C-74, DASH-C-77).
	taskbar := desktop.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if taskbar.Status != http.StatusOK {
		t.Fatalf("read the session = %d %v", taskbar.Status, taskbar.Body)
	}
	apps := front.Taskbar(taskbar)
	if apps != mediaID+","+playerID {
		t.Fatalf("taskbar = %q, want both running windows", apps)
	}
	if focused := windowOf(t, front.Windows(taskbar), secondID); focused["isFocused"] != true {
		t.Fatalf("taskbar session focus = %+v, want the new window in front", focused)
	}

	// A drag moves and a resize changes the window; the session answers the
	// rectangle the browser committed (DASH-C-77).
	moved := setWindow(t, desktop, firstID, "/bounds", map[string]any{"x": 60, "y": 40, "width": 800, "height": 600})
	if bounds := boundsOf(t, front.Window(t, moved)); !sameBounds(bounds, 60, 40, 800, 600) {
		t.Fatalf("moved window bounds = %+v, want 60,40 800x600", bounds)
	}

	// Snapping fills half of the viewport the browser reported; the window
	// state is snapped and the restore rectangle stays the normal one
	// (DASH-C-74, DASH-C-77).
	beforeSnap := boundsOf(t, windowOf(t, front.Windows(taskbar), secondID))
	snapped := setWindow(t, desktop, secondID, "/state", map[string]any{
		"state": "snapped", "edge": "right",
		"viewport": map[string]any{"x": 0, "y": 0, "width": 1280, "height": 900},
	})
	window := front.Window(t, snapped)
	if window["state"] != "snapped" {
		t.Fatalf("snapped window = %+v, want state snapped", window)
	}
	if bounds := boundsOf(t, window); !sameBounds(bounds, 640, 0, 640, 900) {
		t.Fatalf("snapped bounds = %+v, want the right half of 1280x900", bounds)
	}
	if restore := boundsOf(t, map[string]any{"bounds": window["restore"]}); !sameBounds(
		restore,
		number(beforeSnap["x"]), number(beforeSnap["y"]),
		number(beforeSnap["width"]), number(beforeSnap["height"]),
	) {
		t.Fatalf("snapped restore = %+v, want the pre-snap rectangle %+v", restore, beforeSnap)
	}

	// Switching the front window moves the focus without changing the open
	// set, and the taskbar keeps both (DASH-C-74).
	focused := desktop.Call(http.MethodPost, "/api/v1/desktop/windows/"+firstID+"/focus", nil)
	if focused.Status != http.StatusOK {
		t.Fatalf("focus the first window = %d %v", focused.Status, focused.Body)
	}
	if windowOf(t, front.Windows(focused), firstID)["isFocused"] != true {
		t.Fatalf("focused session = %+v, want the first window in front", front.Windows(focused))
	}

	// Minimizing the front window moves the focus to the window still visible;
	// the taskbar keeps it with its minimized state (DASH-C-74, DASH-C-77).
	minimized := setWindow(t, desktop, firstID, "/state", map[string]any{"state": "minimized"})
	after := desktop.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if after.Status != http.StatusOK {
		t.Fatalf("read the session after minimizing = %d %v", after.Status, after.Body)
	}
	if windowOf(t, front.Windows(after), firstID)["state"] != "minimized" {
		t.Fatalf("session after minimizing = %+v, want both windows with the first minimized", front.Windows(after))
	}
	if windowOf(t, front.Windows(after), secondID)["isFocused"] != true {
		t.Fatalf("session after minimizing = %+v, want the visible window focused", front.Windows(after))
	}
	if state := windowOf(t, front.Windows(minimized), firstID)["state"]; state != "minimized" {
		t.Fatalf("minimize answer = %+v, want the state change", state)
	}

	// A pinned application is a layout entry: the dock answers it while the
	// taskbar still lists running windows only (DASH-C-27, DASH-C-77).
	pinned := dock.DockLayout{SchemaVersion: dock.PreferenceLayoutVersion, Position: dock.DockPositionBottom, Pinned: []string{playerID}}
	encoded, err := json.Marshal(pinned)
	if err != nil {
		t.Fatalf("encode the dock layout: %v", err)
	}
	stored := desktop.CallJSON(http.MethodPut, "/api/v1/preferences/"+dock.Identifier+"/"+dock.PreferenceLayout,
		map[string]any{"value": string(encoded)})
	if stored.Status != http.StatusNoContent {
		t.Fatalf("store the dock layout = %d %v", stored.Status, stored.Body)
	}
	read := desktop.Call(http.MethodGet, "/api/v1/dock", nil)
	if read.Status != http.StatusOK {
		t.Fatalf("read the dock = %d %v", read.Status, read.Body)
	}
	if appPinned(t, read, playerID) != true {
		t.Fatalf("dock = %v, want %s pinned", read.Decoded, playerID)
	}
	if taskbarApps := front.Taskbar(after); taskbarApps != mediaID+","+playerID {
		t.Fatalf("taskbar drifted with the dock pin = %q, want running windows only", taskbarApps)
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

// setWindow applies one window-session write.
func setWindow(t *testing.T, desktop *front.Front, window, suffix string, body map[string]any) front.Answer {
	t.Helper()
	answer := desktop.CallJSON(http.MethodPut, "/api/v1/desktop/windows/"+window+suffix, body)
	if answer.Status != http.StatusOK {
		t.Fatalf("write %s = %d %v", suffix, answer.Status, answer.Body)
	}
	return answer
}

// boundsOf reads one rectangle out of a decoded answer.
func boundsOf(t *testing.T, window map[string]any) map[string]any {
	t.Helper()
	bounds, _ := window["bounds"].(map[string]any)
	if bounds == nil {
		t.Fatalf("window = %+v, want bounds", window)
	}
	return bounds
}

// sameBounds compares one rectangle with the expected numbers.
func sameBounds(bounds map[string]any, x, y, width, height float64) bool {
	return number(bounds["x"]) == x && number(bounds["y"]) == y &&
		number(bounds["width"]) == width && number(bounds["height"]) == height
}

func number(value any) float64 {
	number, _ := value.(float64)
	return number
}

// windowOf resolves one window of a session answer.
func windowOf(t *testing.T, windows []map[string]any, id string) map[string]any {
	t.Helper()
	for _, window := range windows {
		if window["id"] == id {
			return window
		}
	}
	t.Fatalf("session windows = %+v, want %q", windows, id)
	return nil
}

// appPinned reports whether one dock answer pins the application.
func appPinned(t *testing.T, answer front.Answer, appID string) bool {
	t.Helper()
	pinned, _ := answer.Decoded["pinned"].([]any)
	for _, item := range pinned {
		if item == appID {
			return true
		}
	}
	return false
}
