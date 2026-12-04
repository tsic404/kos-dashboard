// Package kosdtc154 verifies KOSD-TC-154: a capability the application declares
// fails before the user confirms it, succeeds and is audited after the
// confirmation, fails immediately in the same window after the revocation is
// recorded, and is unusable by an application that never declared it
// (KOSD-AC-71, KOSD-C-14, KOSD-C-75).
//
// The case runs the real front over the acceptance control plane with the audit
// trail the app host writes, so the grant, revocation and every use are the
// records the product produced.
package kosdtc154

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/tests/acceptance/appwindow"
	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

const (
	mediaApp      = "media"
	notesApp      = "notes"
	shellApp      = "shell"
	version       = "1.0.0"
	notifications = "notifications"
)

var (
	mediaDigest = "sha256:" + strings.Repeat("1", 64)
	notesDigest = "sha256:" + strings.Repeat("2", 64)
	shellDigest = "sha256:" + strings.Repeat("3", 64)
)

// permissionState reads one application's listed state for a capability.
func permissionState(t *testing.T, desktop *front.Front, appID, permission string) string {
	t.Helper()
	answer := desktop.Call(http.MethodGet, "/api/v1/apps/"+appID+"/permissions", nil)
	if answer.Status != http.StatusOK {
		t.Fatalf("permissions of %s = %d %v", appID, answer.Status, answer.Body)
	}
	items, _ := answer.Decoded["items"].([]any)
	for _, item := range items {
		entry, _ := item.(map[string]any)
		if entry["name"] == permission {
			state, _ := entry["state"].(string)
			return state
		}
	}
	t.Fatalf("permissions of %s carry no %s: %v", appID, permission, answer.Body)
	return ""
}

// useCapability calls one capability in a window.
func useCapability(t *testing.T, desktop *front.Front, window map[string]any, permission string) front.Answer {
	t.Helper()
	return desktop.Call(http.MethodPost,
		"/api/v1/windows/"+appwindow.WindowID(t, window)+"/capabilities/"+permission, nil)
}

// TestKOSDTC154PermissionConfirmRevokeAndAudit is the case KOSD-TC-154 describes.
func TestKOSDTC154PermissionConfirmRevokeAndAudit(t *testing.T) {
	world := appwindow.Start(t)
	files := apphost.NewMemoryAssets()
	for extension, digest := range map[string]string{"media-ext": mediaDigest, "notes-ext": notesDigest, "shell-ext": shellDigest} {
		if err := files.Publish(extension, version, digest, map[string][]byte{
			"index.html": []byte("<html>" + extension + "</html>"),
		}); err != nil {
			t.Fatalf("publish %s: %v", extension, err)
		}
	}
	audit := &appwindow.Audit{}
	desktop := world.Front(t, front.Options{Assets: files, Auditor: audit},
		appwindow.Contribution(t, appwindow.Manifest(mediaApp, version, "", notifications), mediaDigest),
		appwindow.Contribution(t, appwindow.Manifest(notesApp, version, ""), notesDigest),
		appwindow.Contribution(t, appwindow.Manifest(shellApp, version, "", notifications), shellDigest),
	)

	media, _, _ := appwindow.Open(t, desktop, mediaApp)
	if answer := appwindow.Handshake(t, desktop, media, "https://media.apps.example.test", appwindow.Ready(appwindow.WindowID(t, media))); answer.Status != http.StatusOK {
		t.Fatalf("handshake = %d %v, want a token", answer.Status, answer.Body)
	}
	if state := permissionState(t, desktop, mediaApp, notifications); state != "pending" {
		t.Fatalf("state before the confirmation = %q, want pending", state)
	}

	// The first use is refused until the user confirms the capability.
	refused := useCapability(t, desktop, media, notifications)
	if refused.Status != http.StatusForbidden || front.ErrorCode(refused) != "consent_required" {
		t.Fatalf("use before the confirmation = %d %v, want consent_required", refused.Status, refused.Body)
	}
	if uses := audit.Find("use:"+notifications, "rejected"); len(uses) != 1 {
		t.Fatalf("audit after the refused use = %v, want one rejected use", audit.Records())
	}

	// Confirming records the grant and audits it.
	granted := desktop.Call(http.MethodPut, "/api/v1/apps/"+mediaApp+"/permissions/"+notifications, nil)
	if granted.Status != http.StatusNoContent {
		t.Fatalf("grant = %d %v, want %d", granted.Status, granted.Body, http.StatusNoContent)
	}
	if state := permissionState(t, desktop, mediaApp, notifications); state != "granted" {
		t.Fatalf("state after the grant = %q, want granted", state)
	}
	grants := audit.Find("grant:"+notifications, "accepted")
	if len(grants) != 1 || grants[0].Actor != appwindow.OwnerName || grants[0].Object.Name != mediaApp ||
		grants[0].Object.Kind != "App" || grants[0].Extension != "media-ext" {
		t.Fatalf("grant audit = %v, want one accepted record for the media application", grants)
	}

	// The confirmed capability succeeds and is audited.
	used := useCapability(t, desktop, media, notifications)
	if used.Status != http.StatusNoContent {
		t.Fatalf("use after the grant = %d %v, want %d", used.Status, used.Body, http.StatusNoContent)
	}
	if uses := audit.Find("use:"+notifications, "accepted"); len(uses) != 1 {
		t.Fatalf("audit after the accepted use = %v, want one accepted use", audit.Records())
	}

	// Revoking records the revocation; the same window's capability fails at once.
	revoked := desktop.Call(http.MethodDelete, "/api/v1/apps/"+mediaApp+"/permissions/"+notifications, nil)
	if revoked.Status != http.StatusNoContent {
		t.Fatalf("revoke = %d %v, want %d", revoked.Status, revoked.Body, http.StatusNoContent)
	}
	if state := permissionState(t, desktop, mediaApp, notifications); state != "revoked" {
		t.Fatalf("state after the revocation = %q, want revoked", state)
	}
	if revokes := audit.Find("revoke:"+notifications, "accepted"); len(revokes) != 1 {
		t.Fatalf("revocation audit = %v, want one accepted record", revokes)
	}
	afterRevoke := useCapability(t, desktop, media, notifications)
	if afterRevoke.Status != http.StatusForbidden || front.ErrorCode(afterRevoke) != "permission_revoked" {
		t.Fatalf("use after the revocation = %d %v, want permission_revoked", afterRevoke.Status, afterRevoke.Body)
	}
	if uses := audit.Find("use:"+notifications, "rejected"); len(uses) != 2 {
		t.Fatalf("audit after the revoked use = %v, want two rejected uses", audit.Records())
	}

	// An application that never declared the capability cannot use it, and the
	// refusal records no accepted grant, revocation or use for it.
	notes, _, _ := appwindow.Open(t, desktop, notesApp)
	if answer := appwindow.Handshake(t, desktop, notes, "https://notes.apps.example.test", appwindow.Ready(appwindow.WindowID(t, notes))); answer.Status != http.StatusOK {
		t.Fatalf("notes handshake = %d %v, want a token", answer.Status, answer.Body)
	}
	undeclared := useCapability(t, desktop, notes, notifications)
	if undeclared.Status != http.StatusBadRequest || front.ErrorCode(undeclared) != "invalid_request" {
		t.Fatalf("use by an undeclared application = %d %v, want invalid_request", undeclared.Status, undeclared.Body)
	}
	undeclaredGrant := desktop.Call(http.MethodPut, "/api/v1/apps/"+notesApp+"/permissions/"+notifications, nil)
	if undeclaredGrant.Status != http.StatusBadRequest {
		t.Fatalf("grant by an undeclared application = %d %v, want %d", undeclaredGrant.Status, undeclaredGrant.Body, http.StatusBadRequest)
	}
	for _, record := range audit.Records() {
		if record.Object.Name == notesApp && record.Result == "accepted" {
			t.Fatalf("undeclared application wrote an accepted audit record: %v", record)
		}
	}
	// The browser half drives the same permission flow from inside a window of
	// its own application, so it starts from a fresh pending state.
	appwindow.RunShell(t, "KOSD-TC-154", desktop, "", "", map[string]any{
		"app":        shellApp,
		"permission": notifications,
		"notes":      notesApp,
	})
}
