// Package dashtc148 verifies DASH-TC-148: a layout written from one browser is
// read back unchanged in another browser of the same account; a shrunken
// viewport clamps the bounds without writing the clamp back, and a window on a
// display the second browser no longer has falls back to the primary display
// (DASH-AC-70, DASH-C-27, DASH-C-74).
package dashtc148

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/tests/integration/harness"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/pkg/dock"
	"github.com/tsic404/kos-dashboard/pkg/wm"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	ownerName     = "owner"
	ownerPassword = "owner-password"
	applicationID = "media"
)

// layoutPath is where the shell writes the account's layout: the control
// plane's preference API, under the key DASH-C-27 names.
func layoutPath() string {
	return "/api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceWindowLayout
}

// preferencePath reads the whole preference domain.
func preferencePath() string {
	return "/api/v1/preferences/" + dock.Identifier
}

// contribution is the one window application every browser of the case has.
func contribution(t *testing.T) apphost.Contribution {
	t.Helper()
	return front.Contribution(t, front.Manifest(applicationID, "multi", "normal", 800, 600, "/media"))
}

// startControlPlane boots the real control plane with the desktop package
// installed, so the window-layout key is a declared preference key.
func startControlPlane(t *testing.T) (*harness.Shell, string, *url.URL) {
	t.Helper()
	cluster := harness.Start(t)
	cluster.InstallCRD(t, dock.APIGroup, dock.EntryVersion, dock.EntryKind, dock.EntryResource, true)
	installation := cluster.InstallPackage(t, "dashboard", dock.Declaration(), extension.MemoryArtifacts{})
	shell := cluster.StartShell(t)
	shell.Use(installation)
	owner := shell.SignInOwner(t, ownerName, ownerPassword)
	upstream, err := url.Parse(shell.Accounts.HTTP.URL)
	if err != nil {
		t.Fatalf("parse the control-plane URL: %v", err)
	}
	return shell, owner, upstream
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

// setWindow sends one window-session write and answers its session answer.
func setWindow(t *testing.T, desktop *front.Front, window, suffix string, body map[string]any) front.Answer {
	t.Helper()
	answer := desktop.CallJSON(http.MethodPut, "/api/v1/desktop/windows/"+window+suffix, body)
	if answer.Status != http.StatusOK {
		t.Fatalf("write %s = %d %v", suffix, answer.Status, answer.Body)
	}
	return answer
}

// layoutOf reads the session's layout records.
func layoutOf(t *testing.T, answer front.Answer) wm.WindowLayout {
	t.Helper()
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

// TestTC148CrossBrowserLayoutAndClamp is the case DASH-TC-148 describes.
func TestTC148CrossBrowserLayoutAndClamp(t *testing.T) {
	shell, owner, upstream := startControlPlane(t)
	browserA := front.Start(t, upstream, contribution(t))
	browserB := front.Start(t, upstream, contribution(t))

	// Browser A opens two windows and chooses their bounds, states, workspaces
	// and pinned flags through the session routes (DASH-C-74).
	first := openWindow(t, browserA, map[string]any{"app": applicationID, "path": "/media/a"})
	second := openWindow(t, browserA, map[string]any{"app": applicationID, "path": "/media/b", "display": "left"})
	firstID, secondID := first["id"].(string), second["id"].(string)
	setWindow(t, browserA, firstID, "/bounds", map[string]any{"x": 40, "y": 24, "width": 800, "height": 600})
	setWindow(t, browserA, firstID, "/pinned", map[string]any{"pinned": true})
	setWindow(t, browserA, secondID, "/bounds", map[string]any{"x": 500, "y": 100, "width": 700, "height": 500})
	setWindow(t, browserA, secondID, "/state", map[string]any{"state": "maximized"})
	setWindow(t, browserA, secondID, "/workspace", map[string]any{"workspace": "work"})

	// The shell persists what it sees: the session's layout projection, written
	// through the control-plane preference API (KOSD-C-12).
	session := browserA.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if session.Status != http.StatusOK {
		t.Fatalf("read browser A's session = %d %v", session.Status, session.Body)
	}
	chosen := layoutOf(t, session)
	if len(chosen.Records) != 2 {
		t.Fatalf("session layout = %+v, want both windows", chosen)
	}
	encoded, err := chosen.Encode()
	if err != nil {
		t.Fatalf("encode the layout: %v", err)
	}
	if stored := browserA.CallJSON(http.MethodPut, layoutPath(), map[string]any{"value": encoded}); stored.Status != http.StatusNoContent {
		t.Fatalf("write the layout = %d %v", stored.Status, stored.Body)
	}

	// Browser B is another browser of the same account: it reads the same
	// layout without opening a window (DASH-C-27).
	read := func(viewport, displays string) wm.WindowLayout {
		t.Helper()
		path := "/api/v1/desktop/layout?viewport=" + viewport + displays
		answer := browserB.Call(http.MethodGet, path, nil)
		if answer.Status != http.StatusOK {
			t.Fatalf("read the layout at %s = %d %v", path, answer.Status, answer.Body)
		}
		raw, err := json.Marshal(answer.Decoded["records"])
		if err != nil {
			t.Fatalf("encode records: %v", err)
		}
		var layout wm.WindowLayout
		if err := json.Unmarshal(raw, &layout.Records); err != nil {
			t.Fatalf("decode records: %v", err)
		}
		layout.SchemaVersion = int(answer.Decoded["schemaVersion"].(float64))
		return layout
	}

	same := read("1440x900", "&display=left")
	if len(same.Records) != len(chosen.Records) {
		t.Fatalf("browser B read %+v, want browser A's two records", same.Records)
	}
	for index := range chosen.Records {
		if same.Records[index] != chosen.Records[index] {
			t.Fatalf("browser B record %d = %+v, want %+v", index, same.Records[index], chosen.Records[index])
		}
	}

	// A shrunken viewport clamps the bounds into it without writing the clamp
	// back to the preference (DASH-C-27).
	clamped := read("800x600", "&display=left")
	firstRecord := recordOf(t, clamped, applicationID, 1)
	if firstRecord.X != 0 || firstRecord.Y != 0 || firstRecord.Width != 800 || firstRecord.Height != 600 {
		t.Fatalf("first clamped record = %+v, want it fitted into 800x600", firstRecord)
	}
	secondRecord := recordOf(t, clamped, applicationID, 2)
	if secondRecord.X != 100 || secondRecord.Y != 100 || secondRecord.Width != 700 || secondRecord.Height != 500 {
		t.Fatalf("second clamped record = %+v, want it fitted into 800x600", secondRecord)
	}
	status, stored := shell.Call(t, http.MethodGet, preferencePath(), nil, owner)
	if status != http.StatusOK {
		t.Fatalf("read the stored preference = %d %v", status, stored)
	}
	items, _ := stored["items"].(map[string]any)
	if items[dock.PreferenceWindowLayout] != encoded {
		t.Fatalf("stored layout changed by a clamped read: %v", items)
	}

	// The removed display takes its window back to the primary one.
	fallen := read("800x600", "&display=")
	fallenRecord := recordOf(t, fallen, applicationID, 2)
	if fallenRecord.Display != "" {
		t.Fatalf("record on the removed display = %+v, want it on the primary display", fallenRecord)
	}

	// Windows themselves are session state: browser B has none open, so it
	// restores no open set (DASH-C-74).
	if open := browserB.Call(http.MethodGet, "/api/v1/desktop/windows", nil); len(front.Windows(open)) != 0 {
		t.Fatalf("browser B session = %v, want no restored window", open.Body)
	}

	// Opening and closing a window in browser B neither adds nor removes a
	// record: its session starts from the account's stored layout, and the
	// projection it would persist is still that layout (DASH-C-27).
	bWindow := openWindow(t, browserB, map[string]any{"app": applicationID})
	bSession := browserB.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if bSession.Status != http.StatusOK {
		t.Fatalf("read browser B's session = %d %v", bSession.Status, bSession.Body)
	}
	bLayout := layoutOf(t, bSession)
	if len(bLayout.Records) != len(chosen.Records) {
		t.Fatalf("browser B layout after opening = %+v, want the account's %d records", bLayout.Records, len(chosen.Records))
	}
	for index := range chosen.Records {
		if bLayout.Records[index] != chosen.Records[index] {
			t.Fatalf("browser B record %d = %+v, want %+v", index, bLayout.Records[index], chosen.Records[index])
		}
	}
	closedWindow := browserB.Call(http.MethodDelete, "/api/v1/desktop/windows/"+bWindow["id"].(string), nil)
	if closedWindow.Status != http.StatusOK {
		t.Fatalf("close browser B's window = %d %v", closedWindow.Status, closedWindow.Body)
	}
	after := layoutOf(t, closedWindow)
	if len(after.Records) != len(chosen.Records) {
		t.Fatalf("browser B layout after closing = %+v, want the account's records kept", after.Records)
	}
	bEncoded, err := after.Encode()
	if err != nil {
		t.Fatalf("encode browser B's layout: %v", err)
	}
	if status := browserB.CallJSON(http.MethodPut, layoutPath(), map[string]any{"value": bEncoded}).Status; status != http.StatusNoContent {
		t.Fatalf("write browser B's layout = %d", status)
	}
	status, stored = shell.Call(t, http.MethodGet, preferencePath(), nil, owner)
	if status != http.StatusOK {
		t.Fatalf("read the stored preference = %d %v", status, stored)
	}
	if items, _ := stored["items"].(map[string]any); items[dock.PreferenceWindowLayout] != encoded {
		t.Fatalf("browser B's write replaced the account's layout: %v", items)
	}
}

// TestTC148StaleSessionDoesNotOverwrite checks the lost-update order the review
// names: browser B signs in and reads the empty layout before browser A saves,
// then A saves, and B only opens a window and minimizes it. B must read the
// account's records back and must not write the stale empty collection over
// them; a record B added itself survives as B's own pending write (DASH-C-27).
func TestTC148StaleSessionDoesNotOverwrite(t *testing.T) {
	shell, owner, upstream := startControlPlane(t)
	// B opens a window of another application, so its own record has its own
	// key and cannot stand in for one of A's.
	browserA := front.Start(t, upstream, contribution(t))
	browserB := front.Start(t, upstream, contribution(t),
		front.Contribution(t, front.Manifest("notes", "multi", "normal", 600, 400, "/notes")))

	// B is the stale session: it reads before A has stored anything.
	if read := browserB.Call(http.MethodGet, "/api/v1/desktop/layout?viewport=1440x900&display=", nil); read.Status != http.StatusOK {
		t.Fatalf("browser B's early read = %d %v", read.Status, read.Body)
	}

	// A chooses and stores two records.
	first := openWindow(t, browserA, map[string]any{"app": applicationID, "path": "/media/a"})
	second := openWindow(t, browserA, map[string]any{"app": applicationID, "path": "/media/b", "display": "left"})
	firstID, secondID := first["id"].(string), second["id"].(string)
	setWindow(t, browserA, firstID, "/bounds", map[string]any{"x": 40, "y": 24, "width": 800, "height": 600})
	setWindow(t, browserA, secondID, "/bounds", map[string]any{"x": 500, "y": 100, "width": 700, "height": 500})
	chosen := layoutOf(t, browserA.Call(http.MethodGet, "/api/v1/desktop/windows", nil))
	encoded, err := chosen.Encode()
	if err != nil {
		t.Fatalf("encode browser A's layout: %v", err)
	}
	if stored := browserA.CallJSON(http.MethodPut, layoutPath(), map[string]any{"value": encoded}); stored.Status != http.StatusNoContent {
		t.Fatalf("browser A stores the layout = %d %v", stored.Status, stored.Body)
	}
	storedValue := func() string {
		t.Helper()
		status, answer := shell.Call(t, http.MethodGet, preferencePath(), nil, owner)
		if status != http.StatusOK {
			t.Fatalf("read the stored preference = %d %v", status, answer)
		}
		items, _ := answer["items"].(map[string]any)
		value, _ := items[dock.PreferenceWindowLayout].(string)
		return value
	}
	if got := storedValue(); got != encoded {
		t.Fatalf("stored layout after A's write = %q, want A's value", got)
	}

	// B only opens and minimizes a window, then persists what its session now
	// reports: the stale empty collection must not reach the store.
	bWindow := openWindow(t, browserB, map[string]any{"app": "notes"})
	// B then changes the record it owns: an edit to B's own record must save
	// without dropping A's records.
	setWindow(t, browserB, bWindow["id"].(string), "/bounds", map[string]any{"x": 60, "y": 48, "width": 760, "height": 560})
	setWindow(t, browserB, bWindow["id"].(string), "/state", map[string]any{"state": "minimized"})
	bSession := browserB.Call(http.MethodGet, "/api/v1/desktop/windows", nil)
	if bSession.Status != http.StatusOK {
		t.Fatalf("browser B's session = %d %v", bSession.Status, bSession.Body)
	}
	bLayout := layoutOf(t, bSession)
	seen := make(map[string]wm.Record, len(bLayout.Records))
	for _, record := range bLayout.Records {
		seen[fmt.Sprintf("%s#%d", record.Application, record.Instance)] = record
	}
	for _, record := range chosen.Records {
		key := fmt.Sprintf("%s#%d", record.Application, record.Instance)
		if seen[key] != record {
			t.Fatalf("browser B's read lost A's record %s: %+v", key, seen[key])
		}
	}
	for _, record := range bLayout.Records {
		if record.State == wm.StateMinimized {
			t.Fatalf("browser B's layout carries minimization: %+v", record)
		}
	}
	if bOwn := seen[fmt.Sprintf("notes#%d", int(bWindow["instance"].(float64)))]; bOwn.X != 60 {
		t.Fatalf("browser B's own record = %+v, want its chosen rectangle", bOwn)
	}
	bEncoded, err := bLayout.Encode()
	if err != nil {
		t.Fatalf("encode browser B's layout: %v", err)
	}
	if write := browserB.CallJSON(http.MethodPut, layoutPath(), map[string]any{"value": bEncoded}); write.Status != http.StatusNoContent {
		t.Fatalf("browser B's write = %d %v", write.Status, write.Body)
	}
	after := storedValue()
	var afterLayout wm.WindowLayout
	if err := json.Unmarshal([]byte(after), &afterLayout); err != nil {
		t.Fatalf("decode the stored layout: %v", err)
	}
	for _, record := range chosen.Records {
		key := fmt.Sprintf("%s#%d", record.Application, record.Instance)
		if !hasRecord(afterLayout, record) {
			t.Fatalf("A's record %s was lost after B's write: %+v", key, afterLayout.Records)
		}
	}
	if bOwn := recordOf(t, afterLayout, "notes", int(bWindow["instance"].(float64))); bOwn.X != 60 {
		t.Fatalf("browser B's saved record = %+v, want its chosen rectangle", bOwn)
	}
}

// hasRecord reports whether one layout holds a record with the same key and
// rectangle.
func hasRecord(layout wm.WindowLayout, want wm.Record) bool {
	for _, record := range layout.Records {
		if record == want {
			return true
		}
	}
	return false
}

// recordOf finds one record by its application and instance key.
func recordOf(t *testing.T, layout wm.WindowLayout, application string, instance int) wm.Record {
	t.Helper()
	for _, record := range layout.Records {
		if record.Application == application && record.Instance == instance {
			return record
		}
	}
	t.Fatalf("layout %+v carries no record %s#%d", layout.Records, application, instance)
	return wm.Record{}
}
