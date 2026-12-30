// Package dock contributes the desktop surface of kos-dashboard: the desktop
// entry object class (C-30), the desktop page (C-52) and the preference
// domains (C-27) for the dock layout and the notification read state. Entries
// are user-written; their lifecycle is the declared controller's (C-20), whose
// host contract is on Controller.
//
// The contribution contract (C-18, C-22) and the preference store (C-27) stay
// in kosd; this package only declares what the product serves.
package dock

import (
	"net/http"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/write"
)

// The package identity and the contribution names it declares.
const (
	// Identifier is the extension identity across versions (C-17).
	Identifier = "kos-dashboard"
	// Version is the package version this declaration belongs to.
	Version = "1.0.0"
	// FrameworkVersion is the framework API range the package targets. The
	// controller requests shared-class deletion and the reference matches its
	// target by UID, both served from framework API 1.3 on (KOSD-C-16,
	// KOSD-C-19, KOSD-C-98, KOSD-C-107).
	FrameworkVersion = ">=1.3 <2.0"
	// APIGroup is the extension's own API group; it is never the kernel group
	// (C-19).
	APIGroup = "desktop.kos.tsic.top"
	// EntryKind is the desktop entry object class (C-30).
	EntryKind = "DesktopEntry"
	// EntryResource is the served resource name of the class.
	EntryResource = "desktopentries"
	// EntryVersion is the served version of the class.
	EntryVersion = "v1"
	// PageID is the desktop page identity (C-52).
	PageID = "desktop"
	// PreferenceDock is the dock preference domain: the layout key (C-27).
	PreferenceDock = "dock"
	// PreferenceLayout is the dock layout preference key (C-27).
	PreferenceLayout = "layout"
	// PreferenceNotifications is the notification preference domain: the
	// account's read state (C-27, C-52).
	PreferenceNotifications = "notifications"
	// PreferenceRead is the notification read key in that domain.
	PreferenceRead = "read"
	// PreferenceDashboard is the window-layout preference domain C-27 names
	// `dashboard`; every key of it lands in this extension's domain in the store.
	PreferenceDashboard = "dashboard"
	// PreferenceWindowLayout is the window-layout key in that domain: the
	// account's layout collection, under `dashboard.windowLayout` (C-27).
	PreferenceWindowLayout = "windowLayout"
)

// Visibilities an entry may carry (C-30). The empty value reads as Everyone.
const (
	// VisibilityEveryone shows the entry to every signed-in account.
	VisibilityEveryone = "everyone"
	// VisibilityOwner shows the entry to the account that owns it.
	VisibilityOwner = "owner"
)

// The page actions the desktop page offers: writes on the account's own
// entries and on its preference domain (C-22, C-27). Opening an entry is not
// among them, because a window is browser state and writes nothing. The shell
// fills {name} with the reference it acts on and {namespace} with that
// reference's namespace.
const (
	// ActionAddEntry creates one desktop entry.
	ActionAddEntry = "add-entry"
	// ActionMoveEntry rewrites the visibility and order of one entry.
	ActionMoveEntry = "move-entry"
	// ActionRemoveEntry deletes one entry without touching its application.
	ActionRemoveEntry = "remove-entry"
	// ActionMarkNotificationsRead stores the account's notification read
	// watermark, so the read state follows the account across browsers
	// (C-27, C-52).
	ActionMarkNotificationsRead = "mark-notifications-read"
)

// ShortcutsPath is the browser route this product serves for the signed-in
// account's own desktop entries of one instance (DASH-C-84). The front, not
// the browser, decides the account a read is answered for.
const ShortcutsPath = "/api/v1/desktop/shortcuts"

// entryCollectionPath addresses the entry class for a create. The apiVersion
// names the extension group and the namespace query is the entry's namespace.
// The front stamps the owner from the session before the write leaves it
// (DASH-C-82).
func entryCollectionPath() string {
	return "/api/v1/resources/" + EntryKind + "?apiVersion=" + APIGroup + "/" + EntryVersion +
		"&namespace={namespace}"
}

// entryObjectPath addresses one existing entry: {name} and {namespace}
// identify it and the apiVersion names the extension group.
func entryObjectPath() string {
	return "/api/v1/resources/" + EntryKind + "/{name}?apiVersion=" + APIGroup + "/" + EntryVersion +
		"&namespace={namespace}"
}

// notificationReadPath addresses the signed-in account's notification read
// preference (C-27). The value is the write body's business, so the path names
// only the domain and the key.
func notificationReadPath() string {
	return "/api/v1/preferences/" + Identifier + "/" + PreferenceRead
}

// ControllerImage is the digest-pinned image the installation runs for the
// desktop entry controller (KOSD-C-106). The release build supplies it through
// the packer's -controller-image flag; the source tree carries none, so a
// package packed without it declares no runtime and the control plane reports
// ControllerRuntimeMissing instead of starting an image nobody approved.
var ControllerImage string

// controllerRuntime declares the independent backend only when an image was
// injected; without one the declaration keeps the omitted form that reports
// ControllerRuntimeMissing (KOSD-C-106, KOSD-C-110).
func controllerRuntime() *extension.ControllerRuntime {
	if ControllerImage == "" {
		return nil
	}
	return &extension.ControllerRuntime{
		Image: ControllerImage,
		// ADR-059 lets the installation approve a named single-object delete
		// on this namespaced shared class (KOSD-C-107). The request grants
		// nothing without a matching installation approval.
		SharedClassDelete: []extension.SharedClassDelete{{
			Group: APIGroup, Resource: EntryResource,
		}},
	}
}

// Declaration is the kos-dashboard package (C-18): the entry class, the desktop
// page and the preference domains the page writes.
func Declaration() extension.Declaration {
	return extension.Declaration{
		Identifier:       Identifier,
		Version:          Version,
		FrameworkVersion: FrameworkVersion,
		APIGroup:         APIGroup,
		Contributions: extension.Contributions{
			ObjectClasses: []extension.ObjectClass{{
				Group: APIGroup, Kind: EntryKind, Resource: EntryResource,
				Versions: []string{EntryVersion}, Namespaced: true,
				// The entry names its application as a declarative reference
				// (C-19, C-98), so the kernel blocks deleting that application
				// while the entry exists and lists the referencing entries.
				// UID matching keeps an entry bound to the application
				// instance it was pinned to across same-name replacement.
				References: []extension.Reference{{
					Path: ApplicationRefPath, Group: api.Group, Kind: ApplicationKind,
					MatchTargetUID: true,
				}},
			}},
			Controllers: []extension.Controller{{
				// The lifecycle controller maintains the Reconciled condition
				// and cleanup classification through this package's status
				// subresource and, where the installation approved it, removes
				// the entries of an application that is going away (C-20,
				// KOSD-C-107, DASH-C-30). It never writes the entry's spec.
				// Application changes trigger a round so an uninstall reaches
				// its entries without waiting for an entry change (KOSD-C-78,
				// KOSD-C-79, DASH-C-30); observation grants no write.
				ID:       EntryControllerID,
				Manages:  []extension.GroupKind{{Group: APIGroup, Kind: EntryKind}},
				Observes: []extension.GroupKind{{Group: api.Group, Kind: ApplicationKind}},
				Scope:    extension.WriteScope{Groups: []string{APIGroup}},
				Runtime:  controllerRuntime(),
			}},
			Pages: []extension.Page{DesktopPage()},
			Preferences: []extension.PreferenceSchema{
				{ID: PreferenceDock, Keys: []string{PreferenceLayout}},
				{ID: PreferenceLauncher, Keys: []string{PreferenceLauncherLayout}},
				{ID: PreferenceNotifications, Keys: []string{PreferenceRead}},
				{ID: PreferenceDashboard, Keys: []string{PreferenceWindowLayout}},
			},
		},
		Permissions: []extension.Permission{
			{
				// The desktop page is visible to every signed-in account; a
				// Guest reads it and cannot write entries (C-59).
				Contribution: PageID,
				RequiredRole: string(write.RoleGuest),
			},
			{
				// C-59's default for an extension object class: the global
				// Owner writes entries and every other signed-in role reads
				// them. Widening this class would grant every account that
				// role the same write on every entry, and the platform's
				// class-level grant cannot express "only your own"; the
				// per-account rule is applied on the trusted write path
				// instead (DASH-C-82, KOSD-C-104).
				Contribution:  EntryKind,
				ObjectWriters: []write.Role{write.RoleOwner},
			},
			{
				// The controller reads the kernel application each entry
				// names and its own entry class across the approved namespaces,
				// so the KOSD-C-128 inventory covers every account's stored
				// entries; its write scope stays this package's own group.
				Contribution: EntryControllerID,
				ReadScope: extension.ReadScope{
					Kinds: []extension.GroupKind{
						{Group: api.Group, Kind: ApplicationKind},
						{Group: APIGroup, Kind: EntryKind},
					},
				},
			},
		},
		Retention: []extension.Retention{
			// Entries are user-authored desktop state; an uninstall keeps them
			// so a reinstall restores the same desktop (C-29).
			{Resource: EntryResource, Keep: true},
			// Dock preferences are per-account UI state and follow C-27's
			// default: an uninstall deletes them.
			{Resource: extension.ClassPreferences, Keep: false},
		},
	}
}

// itemReference is the reference the shell dispatches on: the product
// identifier in front of the key is what routes the item to this product
// (KOSD-C-22).
func itemReference(item string) string { return Identifier + "/" + item }

// DesktopPage is the desktop C-52 describes: the entries, the installed
// applications, the recent list the browser holds and the notification centre's
// recent events. Entries carry the modification entry; the notification centre
// carries the account's read-state write.
func DesktopPage() extension.Page {
	return extension.Page{
		ID:           PageID,
		Title:        "桌面",
		Location:     "desktop",
		RequiredRole: string(write.RoleGuest),
		Items: []extension.PageItem{
			{
				ID: "entries", Label: "桌面条目",
				Source: extension.PageSourceObject, Reference: itemReference(EntryKind),
				Action: ActionRemoveEntry,
			},
			{
				ID: "applications", Label: "已安装应用",
				Source: extension.PageSourceObject, Reference: itemReference(ApplicationKind),
				Reason: "桌面只打开应用，不修改应用",
			},
			{
				ID: "recent", Label: "最近使用",
				Source: extension.PageSourceLocal, Store: "desktop.recent",
				Reason: "最近使用只存在于浏览器",
			},
			{
				ID: "notifications", Label: "通知中心",
				Source: extension.PageSourceObject, Reference: itemReference("Event"),
				Action: ActionMarkNotificationsRead,
			},
		},
		Actions: []extension.Action{
			// Pinning and removing stay on the control-plane resource API;
			// the front judges the owner from the session, so a write never
			// names another account (DASH-C-82). Only the class's writer role
			// is offered the write, so a refusal never reaches the shell as a
			// working action.
			{ID: ActionAddEntry, Method: http.MethodPost, Path: entryCollectionPath(),
				RequiredRole: string(write.RoleOwner)},
			{ID: ActionMoveEntry, Method: http.MethodPut, Path: entryObjectPath(),
				RequiredRole: string(write.RoleOwner)},
			{ID: ActionRemoveEntry, Method: http.MethodDelete, Path: entryObjectPath(),
				RequiredRole: string(write.RoleOwner)},
			{ID: ActionMarkNotificationsRead, Method: http.MethodPut, Path: notificationReadPath(),
				RequiredRole: string(write.RoleMember)},
		},
	}
}
