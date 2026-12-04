// Package dashtc170 verifies DASH-TC-170: narrowing the browser is a
// presentation change, not a rewrite of the account's layout. The stored
// arrangement survives the narrowed read; the session keeps both windows,
// their addresses and the unsaved form state; minimizing the front window moves
// focus to the window that is still visible; restoring the width answers the
// arrangement the account chose, and no step of the degradation writes the
// layout preference (DASH-AC-78, DASH-C-27, DASH-C-74, DASH-C-80).
package dashtc170

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/dock"
	"github.com/tsic404/kos-dashboard/pkg/wm"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
	"github.com/tsic404/kos-dashboard/tests/acceptance/scaffold"
)

const (
	// applicationID is the application both windows show.
	applicationID = "media"
	// wide is a browser in which the two 700px windows fit side by side.
	wide = "1440x900"
	// narrow is a browser that cannot present two windows side by side with
	// their titles and primary actions (DASH-C-80).
	narrow = "700x500"
)

// layoutPath is where the shell persists the account's window layout.
func layoutPath() string {
	return "/api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceWindowLayout
}

// preferencePath reads the whole preference domain.
func preferencePath() string {
	return "/api/v1/preferences/" + dock.Identifier
}

// TestTC170LayoutDegradationKeepsWork is the case DASH-TC-170 describes.
func TestTC170LayoutDegradationKeepsWork(t *testing.T) {
	world := scaffold.Start(t)
	desktop := front.Start(t, world.Upstream,
		front.Contribution(t, front.Manifest(applicationID, "multi", "normal", 700, 600, "/media")))

	// Two windows are open side by side and the first holds an unsubmitted
	// form; the account stores that arrangement (DASH-C-27, DASH-C-74).
	first := openWindow(t, desktop, map[string]any{"app": applicationID, "path": "/media/a"})
	second := openWindow(t, desktop, map[string]any{"app": applicationID, "path": "/media/b"})
	firstID, secondID := first["id"].(string), second["id"].(string)
	setWindow(t, desktop, firstID, "/bounds", map[string]any{"x": 0, "y": 0, "width": 700, "height": 600})
	setWindow(t, desktop, secondID, "/bounds", map[string]any{"x": 740, "y": 0, "width": 700, "height": 600})
	setWindow(t, desktop, firstID, "/unsaved", map[string]any{"unsaved": true})
	if focused := desktop.Call(http.MethodPost, "/api/v1/desktop/windows/"+firstID+"/focus", nil); focused.Status != http.StatusOK {
		t.Fatalf("focus the form window = %d %v", focused.Status, focused.Body)
	}
	chosen := sessionLayout(t, desktop)
	encoded, err := chosen.Encode()
	if err != nil {
		t.Fatalf("encode the chosen layout: %v", err)
	}
	if stored := desktop.CallJSON(http.MethodPut, layoutPath(), map[string]any{"value": encoded}); stored.Status != http.StatusNoContent {
		t.Fatalf("store the layout = %d %v", stored.Status, stored.Body)
	}

	// Narrowing clamps what the browser is shown; it writes nothing back, so
	// the account's stored arrangement is still the wide one (DASH-C-27).
	narrowRead := readLayout(t, desktop, narrow)
	if len(narrowRead.Records) != 2 {
		t.Fatalf("narrow layout = %+v, want both window records", narrowRead)
	}
	for _, record := range narrowRead.Records {
		if record.Width > 700 || record.Height > 500 || record.X < 0 || record.Y < 0 ||
			record.X+record.Width > 700 || record.Y+record.Height > 500 {
			t.Fatalf("narrow record = %+v, want it fitted into %s", record, narrow)
		}
	}
	if stored := storedLayout(t, world); stored != encoded {
		t.Fatalf("stored layout after the narrow read = %q, want %q", stored, encoded)
	}

	// The browser session keeps both windows, their addresses and the unsaved
	// form state; the window interaction is not part of the layout domain
	// (DASH-C-74).
	open := desktop.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if open.Status != http.StatusOK {
		t.Fatalf("read the session = %d %v", open.Status, open.Body)
	}
	windows := front.Windows(open)
	if len(windows) != 2 {
		t.Fatalf("narrow session windows = %+v, want both", windows)
	}
	if windowOf(t, windows, firstID)["address"] != "/media/a" || windowOf(t, windows, firstID)["isUnsaved"] != true {
		t.Fatalf("form window in the narrow session = %+v, want its address and unsubmitted form", windowOf(t, windows, firstID))
	}
	if taskbar := front.Taskbar(open); taskbar != applicationID+","+applicationID {
		t.Fatalf("narrow taskbar = %q, want both open windows reachable", taskbar)
	}
	if current := sessionLayout(t, desktop); !sameRecords(current, chosen) {
		t.Fatalf("narrow session layout = %+v, want the chosen arrangement unchanged", current)
	}

	// Minimizing the front window moves focus to a window that is still
	// visible; the minimized window's layout record keeps its normal state
	// (DASH-C-27, DASH-C-74, DASH-C-80).
	minimized := setWindow(t, desktop, firstID, "/state", map[string]any{"state": "minimized"})
	changed, _ := minimized.Decoded["window"].(map[string]any)
	if changed["state"] != "minimized" || changed["isFocused"] != false {
		t.Fatalf("minimized window = %+v, want it minimized and unfocused", changed)
	}
	afterMinimize := desktop.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if afterMinimize.Status != http.StatusOK {
		t.Fatalf("read the session after minimizing = %d %v", afterMinimize.Status, afterMinimize.Body)
	}
	for _, window := range front.Windows(afterMinimize) {
		if window["state"] == "minimized" && window["isFocused"] == true {
			t.Fatalf("minimized window holds focus: %+v", window)
		}
	}
	if windowOf(t, front.Windows(afterMinimize), secondID)["isFocused"] != true {
		t.Fatalf("session after minimizing = %+v, want the visible window focused", front.Windows(afterMinimize))
	}
	if address, _ := afterMinimize.Decoded["address"].(string); address != "/media/b" {
		t.Fatalf("session address after minimizing = %q, want the visible window's /media/b", address)
	}
	record := recordOf(t, sessionLayout(t, desktop), applicationID, 1)
	if record.State == wm.StateMinimized {
		t.Fatalf("layout record after minimizing = %+v, want no minimization in the layout domain", record)
	}

	// Restoring the width answers the arrangement the account chose; the
	// degradation never rewrote it (DASH-C-27, DASH-C-80).
	restored := readLayout(t, desktop, wide)
	if !sameRecords(restored, chosen) {
		t.Fatalf("wide layout after restoring = %+v, want %+v", restored, chosen)
	}
	if stored := storedLayout(t, world); stored != encoded {
		t.Fatalf("stored layout after restoring = %q, want %q", stored, encoded)
	}

	// Restoring the minimized window returns it to the form it held, focused,
	// with the same address and its unsubmitted state (DASH-C-74, DASH-C-80).
	restoredWindow := setWindow(t, desktop, firstID, "/state", map[string]any{"state": "normal"})
	window, _ := restoredWindow.Decoded["window"].(map[string]any)
	if window["state"] != "normal" || window["isFocused"] != true ||
		window["address"] != "/media/a" || window["isUnsaved"] != true {
		t.Fatalf("restored window = %+v, want the form focused with its content", window)
	}
	if address, _ := restoredWindow.Decoded["address"].(string); address != "/media/a" {
		t.Fatalf("session address after restoring = %q, want the form's /media/a", address)
	}
	if stored := storedLayout(t, world); stored != encoded {
		t.Fatalf("stored layout after restoring the window = %q, want %q", stored, encoded)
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

// setWindow applies one window-session write and answers the session answer.
func setWindow(t *testing.T, desktop *front.Front, window, suffix string, body map[string]any) front.Answer {
	t.Helper()
	answer := desktop.CallJSON(http.MethodPut, "/api/v1/desktop/windows/"+window+suffix, body)
	if answer.Status != http.StatusOK {
		t.Fatalf("write %s = %d %v", suffix, answer.Status, answer.Body)
	}
	return answer
}

// sessionLayout reads the session's layout projection.
func sessionLayout(t *testing.T, desktop *front.Front) wm.WindowLayout {
	t.Helper()
	answer := desktop.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if answer.Status != http.StatusOK {
		t.Fatalf("read the session = %d %v", answer.Status, answer.Body)
	}
	raw, found := answer.Decoded["layout"]
	if !found {
		t.Fatalf("session answer carries no layout: %v", answer.Decoded)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("encode the session layout: %v", err)
	}
	var layout wm.WindowLayout
	if err := json.Unmarshal(encoded, &layout); err != nil {
		t.Fatalf("decode the session layout: %v", err)
	}
	return layout
}

// readLayout reads the account's layout as one viewport sees it.
func readLayout(t *testing.T, desktop *front.Front, viewport string) wm.WindowLayout {
	t.Helper()
	answer := desktop.Call(http.MethodGet, "/api/v1/desktop/layout?viewport="+viewport+"&display=", nil)
	if answer.Status != http.StatusOK {
		t.Fatalf("read the layout at %s = %d %v", viewport, answer.Status, answer.Body)
	}
	raw, err := json.Marshal(answer.Decoded["records"])
	if err != nil {
		t.Fatalf("encode the records: %v", err)
	}
	var layout wm.WindowLayout
	if err := json.Unmarshal(raw, &layout.Records); err != nil {
		t.Fatalf("decode the records: %v", err)
	}
	return layout
}

// storedLayout reads the layout value the account's store holds.
func storedLayout(t *testing.T, world *scaffold.World) string {
	t.Helper()
	status, body := world.Shell.Call(t, http.MethodGet, preferencePath(), nil, world.Owner)
	if status != http.StatusOK {
		t.Fatalf("read the preference domain = %d %v", status, body)
	}
	items, _ := body["items"].(map[string]any)
	value, _ := items[dock.PreferenceWindowLayout].(string)
	return value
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

// recordOf resolves one layout record by application and instance.
func recordOf(t *testing.T, layout wm.WindowLayout, application string, instance int) wm.Record {
	t.Helper()
	for _, record := range layout.Records {
		if record.Application == application && record.Instance == instance {
			return record
		}
	}
	t.Fatalf("layout = %+v, want %s#%d", layout, application, instance)
	return wm.Record{}
}

// sameRecords compares two layouts' records.
func sameRecords(left, right wm.WindowLayout) bool {
	leftRaw, leftErr := json.Marshal(left.Records)
	rightRaw, rightErr := json.Marshal(right.Records)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return string(leftRaw) == string(rightRaw)
}
