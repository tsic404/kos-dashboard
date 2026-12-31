// Package scaffold is the shared fixture of the desktop acceptance cases that
// read the control plane as a signed-in account: it boots the acceptance
// cluster, installs the desktop package so its preference domain and entry
// class exist, publishes the install passes a case makes, and hands back one
// Owner session with the control-plane URL the browser front proxies.
//
// The fixtures for terminal_host (DASH-TC-166), DASH-TC-169 and DASH-TC-170 share live here:
// installing further first-party extensions into the same pass, writing events
// about objects the three account roles see differently, seeding an external
// delivery record, and a control plane whose event read can be made to fail so
// the empty and the failed read are told apart.
package scaffold

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/tsic404/kosd/pkg/extension"
	"github.com/tsic404/kosd/pkg/panel"
	"github.com/tsic404/kosd/tests/integration/harness"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// The account every case signs in first. The shared fixture keeps the owner
// name and password the other acceptance cases use.
const (
	// OwnerName is the first Owner account.
	OwnerName = "owner"
	// OwnerPassword is that account's password after the first sign-in.
	OwnerPassword = "owner-password"
)

// World is one running acceptance control plane with the desktop package
// installed and an Owner signed in.
type World struct {
	// Cluster is the API server the control plane owns.
	Cluster *harness.Cluster
	// Shell is the composed control plane every surface reads.
	Shell *harness.Shell
	// Artifacts carries the package content of every installed component.
	Artifacts extension.MemoryArtifacts
	// Owner is the Owner session token.
	Owner string
	// Upstream is the control-plane API base URL the browser front proxies.
	Upstream *url.URL
}

// Start boots the cluster, installs the desktop package, starts the composed
// control plane and signs one Owner in. configure wires the page readers before
// the control plane starts; a case that only reads the desktop aggregate needs
// none.
func Start(t *testing.T, configure ...func(*panel.Config)) *World {
	t.Helper()
	cluster := harness.Start(t)
	cluster.InstallCRD(t, dock.APIGroup, dock.EntryVersion, dock.EntryKind, dock.EntryResource, true)
	artifacts := extension.MemoryArtifacts{}
	installation := cluster.InstallPackage(t, "dashboard", dock.Declaration(), artifacts)
	shell := cluster.StartShell(t, configure...)
	shell.Use(installation)
	owner := shell.SignInOwner(t, OwnerName, OwnerPassword)
	upstream, err := url.Parse(shell.Accounts.HTTP.URL)
	if err != nil {
		t.Fatalf("parse the control-plane URL: %v", err)
	}
	return &World{Cluster: cluster, Shell: shell, Artifacts: artifacts, Owner: owner, Upstream: upstream}
}

// Install adds one component to the cluster and publishes the install pass
// that now covers every component, so the case reads the contributions of all
// of them together.
func (w *World) Install(t *testing.T, name string, declaration extension.Declaration) *extension.Installation {
	t.Helper()
	return w.publish(t, w.Cluster.InstallPackage(t, name, declaration, w.Artifacts))
}

// Reinstall runs one install pass over the components the cluster holds; a case
// calls it after changing a component's disable request.
func (w *World) Reinstall(t *testing.T) *extension.Installation {
	t.Helper()
	return w.publish(t, w.Cluster.ExtensionState(t, w.Artifacts))
}

// publish makes the installation's contributions the ones every surface reads.
func (w *World) publish(t *testing.T, installation *extension.Installation) *extension.Installation {
	t.Helper()
	w.Shell.Use(installation)
	return installation
}

// Event is one cluster event a case writes about an object. The event read of
// the control plane fixes the window and the subject visibility, so the same
// fixtures answer three accounts differently (KOSD-C-64).
type Event struct {
	// Name is the event's name.
	Name string
	// Kind and Subject name the object the event is about.
	Kind    string
	Subject string
	// Type is Normal or Warning.
	Type string
	// Reason and Message are the cause and its detail.
	Reason  string
	Message string
	// LastSeen is the event's time; the read window is the hour ending now.
	LastSeen time.Time
	// Count is how often the event occurred.
	Count int64
}

// CreateEvent writes one event into the acceptance namespace.
func CreateEvent(t *testing.T, cluster *harness.Cluster, event Event) {
	t.Helper()
	count := event.Count
	if count <= 0 {
		count = 1
	}
	stamp := event.LastSeen.UTC().Format(time.RFC3339)
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Event",
		"metadata":   map[string]any{"name": event.Name, "namespace": harness.Namespace},
		"involvedObject": map[string]any{
			"kind": event.Kind, "namespace": harness.Namespace, "name": event.Subject,
		},
		"type": event.Type, "reason": event.Reason, "message": event.Message,
		"count":              count,
		"firstTimestamp":     stamp,
		"lastTimestamp":      stamp,
		"reportingComponent": "kosd",
	}}
	events := cluster.Dynamic.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).
		Namespace(harness.Namespace)
	if _, err := events.Create(t.Context(), object, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create event %s: %v", event.Name, err)
	}
}

// CreateVolume writes one volume owned by owner, so an event about it reaches
// the Owner and the owning member only (KOSD-C-64).
func CreateVolume(t *testing.T, cluster *harness.Cluster, name, owner string) {
	t.Helper()
	cluster.Create(t, harness.KernelVolume(harness.Namespace, name, "shared-rwx", "1Gi", "local", owner, "acceptance-case"))
}

// CreateApplication writes one application with the visibility the event rule
// reads: its owner, the listed members and whether a Guest sees it (KOSD-C-59).
func CreateApplication(t *testing.T, cluster *harness.Cluster, name, owner string, members []string, allowGuests bool) {
	t.Helper()
	body := harness.ApplicationManifest(name, harness.Namespace, "media-template", harness.Namespace, nil, nil)
	spec, _ := body["spec"].(map[string]any)
	spec["owner"] = owner
	listed := make([]any, 0, len(members))
	for _, member := range members {
		listed = append(listed, member)
	}
	spec["visibility"] = map[string]any{"members": listed, "allowGuests": allowGuests}
	cluster.Create(t, &unstructured.Unstructured{Object: body})
}

// The delivery-record class the desktop panel must never list. The fixture
// declares the class itself instead of importing the notification product, so
// the desktop's acceptance stays on the surface it owns (NOTIFY-C-3).
const (
	deliveryGroup    = "notification.kos.tsic.top"
	deliveryVersion  = "v1"
	deliveryKind     = "DeliveryRecord"
	deliveryResource = "deliveryrecords"
	deliveryPhase    = "Delivered"
)

// DeliveryClass installs a component declaring the delivery-record class, so
// the case can seed an external delivery record the desktop panel must never
// list (NOTIFY-C-3, NOTIFY-C-7).
func DeliveryClass(t *testing.T, world *World) {
	t.Helper()
	world.Cluster.InstallCRD(t, deliveryGroup, deliveryVersion,
		deliveryKind, deliveryResource, true)
	world.Install(t, "notification", deliveryDeclaration())
}

// deliveryDeclaration is the smallest package that serves the delivery-record
// class: one object class and nothing the desktop reads (KOSD-C-19).
func deliveryDeclaration() extension.Declaration {
	return extension.Declaration{
		Identifier: "kos-notification",
		Version:    "1.0.0",
		Contributions: extension.Contributions{
			ObjectClasses: []extension.ObjectClass{{
				Group: deliveryGroup, Kind: deliveryKind, Resource: deliveryResource,
				Versions: []string{deliveryVersion}, Namespaced: true,
			}},
		},
	}
}

// CreateDeliveryRecord writes one external delivery record: the record of the
// notification product's own class, never a cluster event.
func CreateDeliveryRecord(t *testing.T, cluster *harness.Cluster, name, subject string) {
	t.Helper()
	records := cluster.Dynamic.Resource(schema.GroupVersionResource{
		Group: deliveryGroup, Version: deliveryVersion, Resource: deliveryResource,
	}).Namespace(harness.Namespace)
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": deliveryGroup + "/" + deliveryVersion,
		"kind":       deliveryKind,
		"metadata":   map[string]any{"name": name, "namespace": harness.Namespace},
		"spec": map[string]any{
			"event": subject, "channel": "email", "subscription": "daily",
		},
		"status": map[string]any{"phase": deliveryPhase},
	}}
	if _, err := records.Create(t.Context(), object, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create delivery record %s: %v", name, err)
	}
}

// Faults is one control plane whose event read can be made to fail while every
// other route stays the real control plane: the empty and the failed read are
// then observed against the same front (DASH-C-79).
type Faults struct {
	server *httptest.Server
	mu     sync.Mutex
	failed bool
}

// FaultyControlPlane proxies upstream and lets the case fail the event read.
func FaultyControlPlane(t *testing.T, upstream *url.URL) *Faults {
	t.Helper()
	faults := &Faults{}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	faults.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/events" && faults.isFailed() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"unavailable","message":"事件读取失败","stage":"read","retryable":true,"requiresUserAction":false,"sideEffects":"none"}}`)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(faults.server.Close)
	return faults
}

// FailEventRead makes the next event reads fail or answer the real control
// plane again.
func (f *Faults) FailEventRead(failed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = failed
}

func (f *Faults) isFailed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

// URL is the control-plane base URL a front proxies.
func (f *Faults) URL(t *testing.T) *url.URL {
	t.Helper()
	base, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatalf("parse the faulty control-plane URL: %v", err)
	}
	return base
}

// MustString reads one nested string out of a decoded answer.
func MustString(t *testing.T, decoded map[string]any, keys ...string) string {
	t.Helper()
	current := any(decoded)
	for _, key := range keys {
		object, ok := current.(map[string]any)
		if !ok {
			t.Fatalf("answer carries no %q: %v", key, decoded)
		}
		current = object[key]
	}
	value, ok := current.(string)
	if !ok {
		t.Fatalf("answer field %v is not a string: %v", keys, decoded)
	}
	return value
}

// ErrorOf reads one refusal envelope out of a decoded answer.
func ErrorOf(decoded map[string]any) map[string]any {
	failure, _ := decoded["error"].(map[string]any)
	return failure
}

// Describe renders one decoded answer for a failure message.
func Describe(decoded map[string]any) string {
	return fmt.Sprintf("%v", decoded)
}
