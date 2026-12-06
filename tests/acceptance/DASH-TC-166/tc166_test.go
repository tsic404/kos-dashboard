// Package dashtc166 verifies DASH-TC-166: the terminal is a native page the
// control plane renders, never an iframe and never a second cluster client.
// The page lists a target, the session state and the audit records with the
// source type DASH-C-52 assigns each; a signed-in account without the page's
// role reaches the same refusal through the browser front that the control
// plane answers directly; disabling the terminal component withdraws the page
// and the session address while another component's page and an application
// window keep working; re-enabling restores the page (DASH-AC-74, DASH-C-22,
// DASH-C-52, KOSD-C-53, KOSD-C-90, KOSD-C-93, KOSD-C-96).
package dashtc166

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
	"github.com/tsic404/kos-dashboard/tests/acceptance/scaffold"
	"github.com/tsic404/kosd/pkg/controlplane"
	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/identity"
	"github.com/tsic404/kosd/pkg/pages"
	"github.com/tsic404/kosd/pkg/panel"
	"github.com/tsic404/kosd/pkg/write"
)

const (
	// terminalComponent is the component the terminal page ships in.
	terminalComponent = "console"
	// terminalExtension is the page-only extension behind that page.
	terminalExtension = "kos-console"
	// terminalPageID is the page the desktop opens from the terminal entry.
	terminalPageID = "terminal"
	// terminalAction connects one selected target; it is the session address.
	terminalAction = "connect"
	// otherComponent and otherPageID keep an independent surface in the same
	// control plane, so disabling the terminal is observable as local.
	otherComponent = "reports"
	otherExtension = "reports-ext"
	otherPageID    = "reports"
	// appID is the window application the session-address check opens.
	appID = "notes"
)

// reference names one page item the way the panel routes it to a product
// reader: the extension identifier, a slash, then the item's own key (KOSD-C-53).
func reference(extensionID, item string) string { return extensionID + "/" + item }

// terminalPage is what the console extension declares: a native page with the
// three source types DASH-C-52 assigns the terminal (target object, session
// state read, audit database) and the one connect action.
func terminalPage() extension.Page {
	return extension.Page{
		ID: terminalPageID, Title: "终端", Location: "native",
		RequiredRole: string(write.RoleMember),
		Items: []extension.PageItem{
			{ID: "target", Label: "目标", Source: extension.PageSourceObject,
				Reference: reference(terminalExtension, "target"), Reason: "目标清单由控制面按权限过滤"},
			{ID: "session", Label: "连接状态", Source: extension.PageSourceRead,
				Reference: reference(terminalExtension, "session"), Reason: "会话状态在读取时取自控制面"},
			{ID: "audit", Label: "审计", Source: extension.PageSourceDatabase,
				Reference: reference(terminalExtension, "audit"), Reason: "审计记录只读"},
		},
		// The connect action admits every role the page admits: a Member and
		// the global Owner both reach it (C-59).
		Actions: []extension.Action{{
			ID: terminalAction, Method: http.MethodPost, Path: "/api/v1/terminal/sessions",
		}},
	}
}

// terminalDeclaration is the page-only package: it declares no `App`, so no
// window and no frame can come from it (KOSD-C-18).
func terminalDeclaration() extension.Declaration {
	return extension.Declaration{
		Identifier: terminalExtension, Version: "1.0.0",
		Contributions: extension.Contributions{Pages: []extension.Page{terminalPage()}},
		Permissions: []extension.Permission{{
			Contribution: terminalPageID, RequiredRole: string(write.RoleMember),
		}},
	}
}

// otherDeclaration is the independent page another component ships.
func otherDeclaration() extension.Declaration {
	return extension.Declaration{
		Identifier: otherExtension, Version: "1.0.0",
		Contributions: extension.Contributions{Pages: []extension.Page{{
			ID: otherPageID, Title: "报表", Location: "panel",
			RequiredRole: string(write.RoleMember),
			Items: []extension.PageItem{{
				ID: "reports", Label: "报表", Source: extension.PageSourceRead,
				Reference: reference(otherExtension, "reports"), Reason: "报表只读",
			}},
		}}},
		Permissions: []extension.Permission{{
			Contribution: otherPageID, RequiredRole: string(write.RoleMember),
		}},
	}
}

// readings answers the terminal page's server items at read time: the target
// the control plane would let this session select, the session's own state and
// its audit metadata.
type readings struct{}

// Read implements pages.Readings.
func (readings) Read(_ context.Context, _ identity.Session, item extension.PageItem) (pages.Reading, *controlplane.Error) {
	var value map[string]any
	switch item.Reference {
	case reference(terminalExtension, "target"):
		value = map[string]any{"kind": "Node", "name": "node-1"}
	case reference(terminalExtension, "session"):
		value = map[string]any{"session": "term-1", "identity": "root@node", "state": "connected"}
	case reference(terminalExtension, "audit"):
		value = map[string]any{"records": 2, "first": "term-1"}
	default:
		value = map[string]any{"reference": item.Reference}
	}
	return pages.Reading{Value: value, ObservedAt: time.Now().UTC()}, nil
}

// summary is one page of the registry read.
type summary struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Location     string   `json:"location"`
	RequiredRole string   `json:"requiredRole"`
	Sources      []string `json:"sources"`
	Actions      []struct {
		ID    string `json:"id"`
		Entry struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"entry"`
	} `json:"actions"`
}

// renderedItem is one page item as the page read renders it.
type renderedItem struct {
	ID         string          `json:"id"`
	Label      string          `json:"label"`
	Source     string          `json:"source"`
	Value      json.RawMessage `json:"value"`
	ObservedAt *time.Time      `json:"observedAt"`
}

// renderedPage is one page read.
type renderedPage struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Items   []renderedItem `json:"items"`
	Actions []struct {
		ID    string `json:"id"`
		Entry struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"entry"`
	} `json:"actions"`
}

// TestTC166TerminalHostBoundary is the case DASH-TC-166 describes.
func TestTC166TerminalHostBoundary(t *testing.T) {
	world := scaffold.Start(t, func(config *panel.Config) {
		config.Now = time.Now
		reader := readings{}
		config.Products = []panel.Product{
			{Identifier: terminalExtension, Readings: reader},
			{Identifier: otherExtension, Readings: reader},
		}
	})
	// The terminal ships in one component; the report page ships in another, so
	// disabling the terminal is judged against a surface it must not disturb.
	world.Install(t, terminalComponent, terminalDeclaration())
	world.Install(t, otherComponent, otherDeclaration())
	desktop := front.Start(t, world.Upstream,
		front.Contribution(t, front.Manifest(appID, "single", "normal", 800, 600, "/notes")))

	// The registry lists the terminal as a native page of its component, with
	// the role the page requires and with none of the application fields a
	// frame entry would need (DASH-C-22, KOSD-C-18).
	term := pageOf(t, registry(t, desktop), terminalPageID)
	if term.Title != "终端" || term.Location != "native" || term.RequiredRole != string(write.RoleMember) {
		t.Fatalf("terminal summary = %+v, want its declared title, native location and Member role", term)
	}
	if sources := sortedStrings(term.Sources); strings.Join(sources, ",") != "database,object,read" {
		t.Fatalf("terminal sources = %v, want the DASH-C-52 object, read and database sources", sources)
	}
	if len(term.Actions) != 1 || term.Actions[0].ID != terminalAction ||
		term.Actions[0].Entry.Method != http.MethodPost || term.Actions[0].Entry.Path != "/api/v1/terminal/sessions" {
		t.Fatalf("terminal actions = %+v, want the declared control-plane connect action", term.Actions)
	}
	if listed := registry(t, desktop); !hasPage(listed, otherPageID) {
		t.Fatalf("page registry = %+v, want the independent report page", listed)
	}

	// The rendered page carries each item with the source type DASH-C-52
	// assigns: the target from the object projection, the session state and
	// output from the read source, the audit from the database source.
	pageAnswer := desktop.Call(http.MethodGet, "/api/v1/pages/"+terminalPageID, nil)
	if pageAnswer.Status != http.StatusOK {
		t.Fatalf("read the terminal page = %d %v", pageAnswer.Status, pageAnswer.Body)
	}
	var page renderedPage
	if err := json.Unmarshal([]byte(pageAnswer.Body), &page); err != nil {
		t.Fatalf("decode the terminal page: %v", err)
	}
	wantSources := map[string]string{"target": "object", "session": "read", "audit": "database"}
	if len(page.Items) != len(wantSources) {
		t.Fatalf("terminal items = %+v, want the three DASH-C-52 items", page.Items)
	}
	for _, item := range page.Items {
		if wantSources[item.ID] != item.Source {
			t.Fatalf("terminal item %q source = %q, want %q", item.ID, item.Source, wantSources[item.ID])
		}
		if item.ObservedAt == nil {
			t.Fatalf("terminal item %q carries no observation", item.ID)
		}
	}
	for _, fragment := range []string{`"name":"node-1"`, `"identity":"root@node"`, `"state":"connected"`, `"records":2`} {
		if !strings.Contains(pageAnswer.Body, fragment) {
			t.Fatalf("terminal page carries no %s: %s", fragment, pageAnswer.Body)
		}
	}

	// No page answer creates a frame: the two checks DASH-C-22 and KOSD-C-18
	// name are the absence of frame fields and the refusal to open the page as
	// an application window.
	for _, field := range []string{"frame", "iframe", "sandbox"} {
		if carriesKey(pageAnswer.Decoded, field) {
			t.Fatalf("terminal page answer carries %q: a native page creates no frame", field)
		}
	}
	if apps := desktop.Call(http.MethodGet, "/api/v1/apps", nil); strings.Contains(apps.Body, terminalPageID) {
		t.Fatalf("application registry = %s, want the terminal page not to be an App", apps.Body)
	}
	opened := desktop.Call(http.MethodPost, "/api/v1/apps/"+terminalPageID+"/windows", nil)
	if opened.Status != http.StatusConflict {
		t.Fatalf("open the terminal page as a window application = %d %v, want %d", opened.Status, opened.Body, http.StatusConflict)
	}
	if carriesKey(opened.Decoded, "frame") {
		t.Fatalf("page window answer carries a frame: %v", opened.Decoded)
	}
	assertNoCredentials(t, "terminal page", pageAnswer.Decoded)

	// One page read through the front answers what the control plane answers
	// directly: the front transfers, it does not carry a second projection
	// (KOSD-C-12, DASH-C-22).
	status, direct := world.Shell.Call(t, http.MethodGet, "/api/v1/pages/"+terminalPageID, nil, world.Owner)
	if status != http.StatusOK {
		t.Fatalf("direct terminal read = %d %v", status, direct)
	}
	if !samePage(pageAnswer.Decoded, direct) {
		t.Fatalf("proxied page = %v, want the direct read %v", pageAnswer.Decoded, direct)
	}

	// An account without the page's role reaches the same refusal through the
	// front that the control plane answers directly: the BFF keeps the
	// control-plane code instead of inventing one (DASH-AC-74).
	guest := world.Shell.Account(t, world.Owner, "guest", "guest-password", write.RoleGuest)
	guestDesktop := front.StartAs(t, world.Upstream, "guest", "guest-password")
	refused := guestDesktop.Call(http.MethodGet, "/api/v1/pages/"+terminalPageID, nil)
	if refused.Status == http.StatusOK {
		t.Fatalf("guest terminal read = %d %v, want a refusal", refused.Status, refused.Body)
	}
	directStatus, directRefusal := world.Shell.Call(t, http.MethodGet, "/api/v1/pages/"+terminalPageID, nil, guest)
	if refused.Status != directStatus {
		t.Fatalf("proxied guest refusal = %d, direct = %d: the BFF changed the control-plane code",
			refused.Status, directStatus)
	}
	if !reflect.DeepEqual(scaffold.ErrorOf(refused.Decoded), directRefusal["error"]) {
		t.Fatalf("proxied guest envelope = %v, want the control plane's %v",
			scaffold.ErrorOf(refused.Decoded), directRefusal["error"])
	}
	if hasPage(registry(t, guestDesktop), terminalPageID) {
		t.Fatalf("guest page registry lists the terminal, want an account without its role to see no entry")
	}

	// A terminal session address that the control plane refuses is refused
	// identically through the front; the front adds no session path of its own.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		proxied := desktop.Call(method, "/api/v1/terminal/sessions", nil)
		directStatus, directBody := world.Shell.Call(t, method, "/api/v1/terminal/sessions", nil, world.Owner)
		if proxied.Status != directStatus || !reflect.DeepEqual(scaffold.ErrorOf(proxied.Decoded), directBody["error"]) {
			t.Fatalf("%s session address through the front = %d %v, direct = %d %v",
				method, proxied.Status, proxied.Body, directStatus, directBody)
		}
	}

	// Disabling the terminal component withdraws the entry and the session
	// address, while the other component's page and an application window keep
	// working (DASH-AC-74, KOSD-28).
	world.Cluster.SetComponentDisabled(t, terminalComponent, true)
	world.Reinstall(t)
	if listed := registry(t, desktop); hasPage(listed, terminalPageID) {
		t.Fatalf("page registry after disabling the terminal = %+v, want its entry gone", listed)
	}
	if gone := desktop.Call(http.MethodGet, "/api/v1/pages/"+terminalPageID, nil); gone.Status != http.StatusNotFound {
		t.Fatalf("disabled terminal page = %d %v, want %d", gone.Status, gone.Body, http.StatusNotFound)
	}
	if kept := desktop.Call(http.MethodGet, "/api/v1/pages/"+otherPageID, nil); kept.Status != http.StatusOK {
		t.Fatalf("report page after disabling the terminal = %d %v, want it untouched", kept.Status, kept.Body)
	}
	window := desktop.CallJSON(http.MethodPost, "/api/v1/desktop/windows", map[string]any{"app": appID})
	if window.Status != http.StatusAccepted {
		t.Fatalf("open an application window after disabling the terminal = %d %v", window.Status, window.Body)
	}

	// Re-enabling restores the page and the session address (KOSD-28).
	world.Cluster.SetComponentDisabled(t, terminalComponent, false)
	world.Reinstall(t)
	if restored := desktop.Call(http.MethodGet, "/api/v1/pages/"+terminalPageID, nil); restored.Status != http.StatusOK {
		t.Fatalf("re-enabled terminal page = %d %v, want %d", restored.Status, restored.Body, http.StatusOK)
	}
	if listed := registry(t, desktop); !hasPage(listed, terminalPageID) || !hasPage(listed, otherPageID) {
		t.Fatalf("page registry after re-enabling = %+v, want both pages", listed)
	}
}

// registry reads the page registry the navigation is built from.
func registry(t *testing.T, desktop *front.Front) []summary {
	t.Helper()
	answer := desktop.Call(http.MethodGet, "/api/v1/pages", nil)
	if answer.Status != http.StatusOK {
		t.Fatalf("read the page registry = %d %v", answer.Status, answer.Body)
	}
	var listed struct {
		Items []summary `json:"items"`
	}
	if err := json.Unmarshal([]byte(answer.Body), &listed); err != nil {
		t.Fatalf("decode the page registry: %v", err)
	}
	return listed.Items
}

// pageOf resolves one listed page.
func pageOf(t *testing.T, items []summary, id string) summary {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("page registry = %+v, want page %q", items, id)
	return summary{}
}

// hasPage reports whether the registry lists one page.
func hasPage(items []summary, id string) bool {
	for _, item := range items {
		if item.ID == id {
			return true
		}
	}
	return false
}

// sortedStrings sorts one string list.
func sortedStrings(values []string) []string {
	copied := append([]string(nil), values...)
	sort.Strings(copied)
	return copied
}

// samePage compares one proxied page read with the direct control-plane answer
// ignoring the read-time observation, which every read stamps anew.
func samePage(proxied map[string]any, direct map[string]any) bool {
	return sameJSON(withoutObservation(proxied), withoutObservation(direct))
}

// withoutObservation drops every observation stamp from one decoded read.
func withoutObservation(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		copied := make(map[string]any, len(typed))
		for key, nested := range typed {
			if key == "observedAt" || key == "stale" {
				continue
			}
			copied[key] = withoutObservation(nested)
		}
		return copied
	case []any:
		copied := make([]any, 0, len(typed))
		for _, nested := range typed {
			copied = append(copied, withoutObservation(nested))
		}
		return copied
	default:
		return value
	}
}

// sameJSON compares two decoded values by their JSON encoding.
func sameJSON(left, right any) bool {
	leftRaw, leftErr := json.Marshal(left)
	rightRaw, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return string(leftRaw) == string(rightRaw)
}

// forbiddenCredentialFields are the field fragments a browser answer must never
// name (KOSD-F-9).
var forbiddenCredentialFields = []string{"kubeconfig", "serviceaccounttoken", "clientkeydata", "clientcertificatedata"}

// normalizeField folds a field name for comparison.
func normalizeField(name string) string {
	return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(name, "-", ""), "_", ""))
}

// walkFields visits every field name of one decoded JSON value.
func walkFields(value any, visit func(string)) {
	switch typed := value.(type) {
	case map[string]any:
		for name, nested := range typed {
			visit(name)
			walkFields(nested, visit)
		}
	case []any:
		for _, nested := range typed {
			walkFields(nested, visit)
		}
	}
}

// assertNoCredentials checks that no answer the browser receives carries a
// kubeconfig or a service-account token (KOSD-F-9).
func assertNoCredentials(t *testing.T, label string, value any) {
	t.Helper()
	walkFields(value, func(name string) {
		normalized := normalizeField(name)
		for _, forbidden := range forbiddenCredentialFields {
			if strings.Contains(normalized, forbidden) {
				t.Fatalf("%s carries %q: the browser must never receive cluster credentials (KOSD-F-9)", label, name)
			}
		}
	})
}

// carriesKey reports whether one decoded answer names a key containing key.
func carriesKey(value any, key string) bool {
	target := normalizeField(key)
	found := false
	walkFields(value, func(name string) {
		if strings.Contains(normalizeField(name), target) {
			found = true
		}
	})
	return found
}
