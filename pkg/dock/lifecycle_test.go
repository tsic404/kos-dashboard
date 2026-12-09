package dock_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/tsic404/kos-dashboard/pkg/dock"
	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/api/v1beta1"
	"github.com/tsic404/kosd/pkg/app"
	"github.com/tsic404/kosd/pkg/markers"
	"github.com/tsic404/kosd/pkg/reconcile"
	"github.com/tsic404/kosd/pkg/state"
	"github.com/tsic404/kosd/pkg/write"
)

// The namespace every fixture lives in.
const lifecycleNamespace = "apps"

// lifecycleScheme registers the two classes the controller reads, so the fake
// client can list them.
func lifecycleScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: dock.APIGroup, Version: dock.EntryVersion, Kind: dock.EntryKind}, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: dock.APIGroup, Version: dock.EntryVersion, Kind: dock.EntryKind + "List"}, &unstructured.UnstructuredList{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: api.Group, Version: v1beta1.Version, Kind: dock.ApplicationKind}, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: api.Group, Version: v1beta1.Version, Kind: dock.ApplicationKind + "List"}, &unstructured.UnstructuredList{})
	return scheme
}

// lifecycleListKinds maps the served resources to their list kinds.
func lifecycleListKinds() map[schema.GroupVersionResource]string {
	return map[schema.GroupVersionResource]string{
		{Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource}: dock.EntryKind + "List",
		{Group: api.Group, Version: v1beta1.Version, Resource: "applications"}:           dock.ApplicationKind + "List",
	}
}

// lifecycleClient builds the fake dynamic client the controller reads and writes
// through. The fake's own apply decodes its patch with a strategic merge, which
// refuses an unstructured object, so the apply is intercepted by mergeApply,
// which merges the fields of the document the way the real server does.
func lifecycleClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(lifecycleScheme(), lifecycleListKinds(), objects...)
	client.PrependReactor("patch", "*", mergeApply(client.Tracker()))
	return client
}

// mergeApply runs a full-object server-side apply against the fake tracker: it
// decodes the apply patch into a document, overlays the document's spec and
// status onto the stored object, and stores the result. A document that omits a
// field leaves that field as the last writer left it, which is the merge a real
// server runs for the whole-object apply this controller writes.
func mergeApply(tracker clienttesting.ObjectTracker) clienttesting.ReactionFunc {
	return func(action clienttesting.Action) (bool, runtime.Object, error) {
		patch, ok := action.(clienttesting.PatchActionImpl)
		if !ok || patch.GetPatchType() != types.ApplyPatchType {
			return false, nil, nil
		}
		// A JSON number decodes as a float the converter refuses to read back
		// into an int64 field, so whole numbers are turned back into integers
		// before the document is merged.
		decoder := json.NewDecoder(bytes.NewReader(patch.GetPatch()))
		decoder.UseNumber()
		document := &unstructured.Unstructured{Object: map[string]any{}}
		if err := decoder.Decode(&document.Object); err != nil {
			return true, nil, err
		}
		normalizeWholeNumbers(document.Object)
		raw, err := tracker.Get(patch.GetResource(), patch.GetNamespace(), patch.GetName(), metav1.GetOptions{})
		if err != nil {
			return true, nil, err
		}
		current, ok := raw.(*unstructured.Unstructured)
		if !ok {
			return true, nil, nil
		}
		applied, found, err := unstructured.NestedMap(document.Object, "spec")
		if err != nil {
			return true, nil, err
		}
		merged := currentSpec(current)
		if found {
			merged = mergeMap(merged, applied)
		}
		// The controller owns spec.applicationRef: an apply that omits the
		// field removes it, the way server-side apply removes a field its
		// manager no longer submits. User-authored spec fields stay stored.
		if _, submitted := applied["applicationRef"]; !found || !submitted {
			delete(merged, "applicationRef")
		}
		if err := unstructured.SetNestedMap(current.Object, merged, "spec"); err != nil {
			return true, nil, err
		}
		if status, found, err := unstructured.NestedMap(document.Object, "status"); err != nil {
			return true, nil, err
		} else if found {
			if err := unstructured.SetNestedMap(current.Object, status, "status"); err != nil {
				return true, nil, err
			}
		}
		if err := tracker.Update(patch.GetResource(), current, patch.GetNamespace(), metav1.UpdateOptions{}); err != nil {
			return true, nil, err
		}
		updated, err := tracker.Get(patch.GetResource(), patch.GetNamespace(), patch.GetName(), metav1.GetOptions{})
		if err != nil {
			return true, nil, err
		}
		return true, updated, nil
	}
}

// normalizeWholeNumbers turns every whole JSON number in a decoded document
// into an int64, so the unstructured converter can read it back into an int64
// field instead of refusing the json.Number or a float.
func normalizeWholeNumbers(object map[string]any) {
	for key, value := range object {
		object[key] = wholeNumber(value)
	}
}

func wholeNumber(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if whole, err := typed.Int64(); err == nil {
			return whole
		}
		return typed
	case map[string]any:
		normalizeWholeNumbers(typed)
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = wholeNumber(item)
		}
		return typed
	default:
		return value
	}
}

// currentSpec reads the stored spec; a missing one is an empty map.
func currentSpec(object *unstructured.Unstructured) map[string]any {
	spec, found, err := unstructured.NestedMap(object.Object, "spec")
	if err != nil || !found {
		return map[string]any{}
	}
	return spec
}

// mergeMap overlays the fields of an apply document onto the stored map.
func mergeMap(stored, document map[string]any) map[string]any {
	merged := make(map[string]any, len(stored)+len(document))
	for key, value := range stored {
		merged[key] = value
	}
	for key, value := range document {
		merged[key] = value
	}
	return merged
}

// lifecycleWriter builds the write path the host declares for this controller:
// this package's resource name and the write scope of its contribution.
func lifecycleWriter(client *dynamicfake.FakeDynamicClient) *write.Writer {
	return &write.Writer{
		Dynamic: client,
		Resources: map[schema.GroupKind]string{
			{Group: dock.APIGroup, Kind: dock.EntryKind}: dock.EntryResource,
		},
		Scope: dock.Declaration().Contributions.Controllers[0].Scope.Admit(),
	}
}

// lifecycleEntry builds one stored entry naming an application. The entry
// carries the managed-by marker KOS writes at creation, so the writer admits the
// extension reconciler's write to it (C-02).
func lifecycleEntry(name, application string, generation int64) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dock.APIGroup + "/" + dock.EntryVersion,
		"kind":       dock.EntryKind,
		"metadata": map[string]any{
			"name": name, "namespace": lifecycleNamespace,
			"labels": map[string]any{markers.ManagedBy: write.ManagedByValue},
		},
		"spec": map[string]any{"application": application},
	}}
	object.SetGeneration(generation)
	return object
}

// lifecycleApplication builds one stored application in a phase.
func lifecycleApplication(name, phase string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": api.Group + "/" + v1beta1.Version,
		"kind":       dock.ApplicationKind,
		"metadata":   map[string]any{"name": name, "namespace": lifecycleNamespace},
		"status":     map[string]any{"phase": phase},
	}}
}

// deletingApplication builds one application whose uninstall has started.
func deletingApplication(name string) *unstructured.Unstructured {
	object := lifecycleApplication(name, app.PhaseUninstalling)
	object.SetDeletionTimestamp(&metav1.Time{Time: metav1.Now().Add(-time.Minute)})
	return object
}

// applyCount counts the apply writes the fake client recorded.
func applyCount(client *dynamicfake.FakeDynamicClient) int {
	count := 0
	for _, action := range client.Actions() {
		patch, ok := action.(clienttesting.PatchAction)
		if ok && patch.GetPatchType() == types.ApplyPatchType {
			count++
		}
	}
	return count
}

// deleteActions counts the delete calls the fake client recorded for one
// resource.
func deleteActions(client *dynamicfake.FakeDynamicClient, resource string) int {
	count := 0
	for _, action := range client.Actions() {
		deleted, ok := action.(clienttesting.DeleteAction)
		if ok && deleted.GetResource().Resource == resource {
			count++
		}
	}
	return count
}

// storedEntries lists the entry names still stored.
func storedEntries(t *testing.T, client *dynamicfake.FakeDynamicClient) []string {
	t.Helper()
	list, err := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(metav1.NamespaceAll).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list desktop entries: %v", err)
	}
	names := make([]string, 0, len(list.Items))
	for index := range list.Items {
		names = append(names, list.Items[index].GetName())
	}
	return names
}

// storedEntry reads one stored entry.
func storedEntry(t *testing.T, client *dynamicfake.FakeDynamicClient, name string) *unstructured.Unstructured {
	t.Helper()
	object, err := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(lifecycleNamespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read desktop entry %s: %v", name, err)
	}
	return object
}

// storedCondition reads the Reconciled condition the controller wrote.
func storedCondition(t *testing.T, object *unstructured.Unstructured) metav1.Condition {
	t.Helper()
	raw, found, err := unstructured.NestedSlice(object.Object, "status", "conditions")
	if err != nil || !found {
		t.Fatalf("entry %s carries no conditions: found %v err %v", object.GetName(), found, err)
	}
	conditions := make([]metav1.Condition, 0, len(raw))
	for _, item := range raw {
		encoded, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var condition metav1.Condition
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(encoded, &condition); err != nil {
			t.Fatalf("decode the condition of entry %s: %v", object.GetName(), err)
		}
		conditions = append(conditions, condition)
	}
	condition, ok := state.Find(conditions, api.ConditionReconciled)
	if !ok {
		t.Fatalf("entry %s carries no %s condition: %+v", object.GetName(), api.ConditionReconciled, conditions)
	}
	return condition
}

// storedReference reads the declarative reference the entry registered, as the
// empty string when the field is absent.
func storedReference(t *testing.T, object *unstructured.Unstructured) string {
	t.Helper()
	name, _, err := unstructured.NestedString(object.Object, "spec", "applicationRef", "name")
	if err != nil {
		t.Fatalf("read the reference of entry %s: %v", object.GetName(), err)
	}
	return name
}

// storedReferencePresent reports whether the entry still names an application.
func storedReferencePresent(t *testing.T, object *unstructured.Unstructured) bool {
	t.Helper()
	_, found, err := unstructured.NestedMap(object.Object, "spec", "applicationRef")
	if err != nil {
		t.Fatalf("read the reference of entry %s: %v", object.GetName(), err)
	}
	return found
}

// roundEntry runs one round for one entry.
func roundEntry(t *testing.T, controller *dock.Controller, name string) {
	t.Helper()
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: dock.EntryKind, Namespace: lifecycleNamespace, Name: name,
	}); err != nil {
		t.Fatalf("reconcile desktop entry %s: %v", name, err)
	}
}

// roundApplication runs one round for one application, which reconciles every
// entry that names it.
func roundApplication(t *testing.T, controller *dock.Controller, name string) {
	t.Helper()
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: dock.ApplicationKind, Namespace: lifecycleNamespace, Name: name,
	}); err != nil {
		t.Fatalf("reconcile entries of application %s: %v", name, err)
	}
}

// TestNewController__WiresTheDeclaredClients proves the constructor binds the
// clients the config carries: a round reads its fixture through the injected
// Dynamic and writes its status through the injected Writer.
func TestNewController__WiresTheDeclaredClients(t *testing.T) {
	reader := lifecycleClient(lifecycleEntry("desktop", "media", 1), lifecycleApplication("media", app.PhaseReady))
	writer := lifecycleClient(lifecycleEntry("desktop", "media", 1))
	controller := dock.NewController(dock.Config{Dynamic: reader, Writer: lifecycleWriter(writer)})

	roundEntry(t, controller, "desktop")

	if _, found, err := unstructured.NestedMap(storedEntry(t, reader, "desktop").Object, "status"); err != nil || found {
		t.Fatalf("the injected reader received the write: found %v err %v", found, err)
	}
	if condition := storedCondition(t, storedEntry(t, writer, "desktop")); condition.Reason != dock.ReasonEntryReady {
		t.Fatalf("condition = %+v, want %s through the injected writer", condition, dock.ReasonEntryReady)
	}
}

// TestReconcileEntryKind__ResolvesTheEntry walks an entry request through every
// state of the application it names: absent, going away, unusable and ready.
func TestReconcileEntryKind__ResolvesTheEntry(t *testing.T) {
	cases := []struct {
		name          string
		application   *unstructured.Unstructured
		wantPresent   bool
		wantStatus    metav1.ConditionStatus
		wantReason    string
		wantReference string
	}{
		{
			name:        "absent application removes the entry",
			application: nil,
			wantPresent: false,
		},
		{
			name:        "uninstalling application removes the entry",
			application: deletingApplication("media"),
			wantPresent: false,
		},
		{
			name:          "unusable application keeps the entry with its reason",
			application:   lifecycleApplication("media", app.PhasePending),
			wantPresent:   true,
			wantStatus:    metav1.ConditionFalse,
			wantReason:    dock.ReasonApplicationNotReady,
			wantReference: "media",
		},
		{
			name:          "ready application keeps the entry ready",
			application:   lifecycleApplication("media", app.PhaseReady),
			wantPresent:   true,
			wantStatus:    metav1.ConditionTrue,
			wantReason:    dock.ReasonEntryReady,
			wantReference: "media",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			objects := []runtime.Object{lifecycleEntry("desktop", "media", 1)}
			if test.application != nil {
				objects = append(objects, test.application)
			}
			client := lifecycleClient(objects...)
			controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
			roundEntry(t, controller, "desktop")
			names := storedEntries(t, client)
			if !test.wantPresent {
				if len(names) != 0 {
					t.Fatalf("entries stored = %v, want the entry gone", names)
				}
				return
			}
			if len(names) != 1 || names[0] != "desktop" {
				t.Fatalf("entries stored = %v, want desktop kept", names)
			}
			stored := storedEntry(t, client, "desktop")
			condition := storedCondition(t, stored)
			if condition.Status != test.wantStatus || condition.Reason != test.wantReason {
				t.Fatalf("condition = %+v, want status %s reason %s", condition, test.wantStatus, test.wantReason)
			}
			if got := storedReference(t, stored); got != test.wantReference {
				t.Fatalf("reference name = %q, want %q", got, test.wantReference)
			}
		})
	}
}

// TestReconcileEntryWithUnreadableSpec__WritesEntryUnresolved proves an entry
// whose spec the controller cannot decode is kept and marked unresolved.
func TestReconcileEntryWithUnreadableSpec__WritesEntryUnresolved(t *testing.T) {
	client := lifecycleClient(lifecycleApplication("media", app.PhaseReady))
	resource := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(lifecycleNamespace)
	entry := lifecycleEntry("broken", "media", 1)
	if err := unstructured.SetNestedField(entry.Object, "not-a-string", "spec", "order"); err != nil {
		t.Fatalf("break the spec: %v", err)
	}
	if _, err := resource.Create(context.Background(), entry, metav1.CreateOptions{}); err != nil {
		t.Fatalf("store the broken entry: %v", err)
	}
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "broken")
	stored := storedEntry(t, client, "broken")
	condition := storedCondition(t, stored)
	if condition.Status != metav1.ConditionFalse || condition.Reason != dock.ReasonEntryUnresolved {
		t.Fatalf("condition = %+v, want False %s", condition, dock.ReasonEntryUnresolved)
	}
	if storedReferencePresent(t, stored) {
		t.Fatal("an unresolved entry registered a reference")
	}
}

// TestReconcileEntryWithoutApplication__WritesEntryUnresolved proves an entry
// that names no application is kept and marked unresolved.
func TestReconcileEntryWithoutApplication__WritesEntryUnresolved(t *testing.T) {
	client := lifecycleClient()
	resource := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(lifecycleNamespace)
	entry := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dock.APIGroup + "/" + dock.EntryVersion,
		"kind":       dock.EntryKind,
		"metadata": map[string]any{
			"name": "bare", "namespace": lifecycleNamespace,
			"labels": map[string]any{markers.ManagedBy: write.ManagedByValue},
		},
		"spec": map[string]any{"displayName": "bare"},
	}}
	if _, err := resource.Create(context.Background(), entry, metav1.CreateOptions{}); err != nil {
		t.Fatalf("store the bare entry: %v", err)
	}
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "bare")
	stored := storedEntry(t, client, "bare")
	condition := storedCondition(t, stored)
	if condition.Status != metav1.ConditionFalse || condition.Reason != dock.ReasonEntryUnresolved {
		t.Fatalf("condition = %+v, want False %s", condition, dock.ReasonEntryUnresolved)
	}
}

// TestReconcileEntryOfMissingEntry__IsQuiet proves a request for an entry that is
// gone reconciles to nothing.
func TestReconcileEntryOfMissingEntry__IsQuiet(t *testing.T) {
	client := lifecycleClient()
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "ghost")
	if names := storedEntries(t, client); len(names) != 0 {
		t.Fatalf("entries stored = %v, want none", names)
	}
}

// TestReconcileUnknownKind__IsANoop proves a request for a class this controller
// does not serve writes nothing.
func TestReconcileUnknownKind__IsANoop(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1), lifecycleApplication("media", app.PhaseReady))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: "Endpoint", Namespace: lifecycleNamespace, Name: "media",
	}); err != nil {
		t.Fatalf("reconcile an unknown kind: %v", err)
	}
	stored := storedEntry(t, client, "desktop")
	if _, found, err := unstructured.NestedMap(stored.Object, "status"); err != nil || found {
		t.Fatalf("an unknown-kind round wrote a status: found %v err %v", found, err)
	}
}

// TestReconcileApplicationKind__ReconcilesOnlyItsEntries proves an application
// round reaches the entries naming it and skips the others.
func TestReconcileApplicationKind__ReconcilesOnlyItsEntries(t *testing.T) {
	client := lifecycleClient(
		lifecycleEntry("media-entry", "media", 1),
		lifecycleEntry("photos-entry", "photos", 1),
		lifecycleApplication("media", app.PhaseReady),
		lifecycleApplication("photos", app.PhaseReady),
	)
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundApplication(t, controller, "media")
	stored := storedEntry(t, client, "media-entry")
	if condition := storedCondition(t, stored); condition.Reason != dock.ReasonEntryReady {
		t.Fatalf("media-entry condition = %+v, want %s", condition, dock.ReasonEntryReady)
	}
	other := storedEntry(t, client, "photos-entry")
	if _, found, err := unstructured.NestedMap(other.Object, "status"); err != nil || found {
		t.Fatalf("photos-entry was reconciled by a media round: found %v err %v", found, err)
	}
}

// TestSync__SweepsEntriesOfUninstalledApplications proves Sync reconciles every
// stored entry, so an entry whose application is gone is removed before the
// class is served again.
func TestSync__SweepsEntriesOfUninstalledApplications(t *testing.T) {
	client := lifecycleClient(
		lifecycleEntry("kept", "media", 1),
		lifecycleEntry("stale", "gone", 1),
		lifecycleApplication("media", app.PhaseReady),
	)
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if err := controller.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	names := storedEntries(t, client)
	if len(names) != 1 || names[0] != "kept" {
		t.Fatalf("entries stored = %v, want only kept", names)
	}
}

// TestWriteAfterAnUnchangedRound__WritesNothing proves a round that
// observed what the entry already says takes the short-circuit: no apply reaches
// the cluster, because a write would only move the resource version (C-06).
func TestWriteAfterAnUnchangedRound__WritesNothing(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1), lifecycleApplication("media", app.PhaseReady))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "desktop")
	if condition := storedCondition(t, storedEntry(t, client, "desktop")); condition.Reason != dock.ReasonEntryReady {
		t.Fatalf("condition = %+v, want %s", condition, dock.ReasonEntryReady)
	}
	applies := applyCount(client)
	if applies == 0 {
		t.Fatal("the first round wrote nothing, so the short-circuit proves nothing")
	}
	roundEntry(t, controller, "desktop")
	if after := applyCount(client); after != applies {
		t.Fatalf("an unchanged round wrote %d more times, want none", after-applies)
	}
}

// TestWriteOfAnUnresolvedEntry__CarriesNoReference proves the write path runs with
// a nil reference when the entry cannot be resolved: the round writes the
// unresolved condition and registers no application reference. The server-side
// apply the writer runs against the fake client merges rather than prunes, so
// the observable on the fake is the condition and the absence of a fresh
// reference from the round.
func TestWriteOfAnUnresolvedEntry__CarriesNoReference(t *testing.T) {
	client := lifecycleClient()
	resource := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(lifecycleNamespace)
	entry := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dock.APIGroup + "/" + dock.EntryVersion,
		"kind":       dock.EntryKind,
		"metadata": map[string]any{
			"name": "bare", "namespace": lifecycleNamespace,
			"labels": map[string]any{markers.ManagedBy: write.ManagedByValue},
		},
		"spec": map[string]any{"displayName": "bare"},
	}}
	if _, err := resource.Create(context.Background(), entry, metav1.CreateOptions{}); err != nil {
		t.Fatalf("store the bare entry: %v", err)
	}
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "bare")
	stored := storedEntry(t, client, "bare")
	if storedReferencePresent(t, stored) {
		t.Fatal("a round that names no application registered a reference")
	}
	if condition := storedCondition(t, stored); condition.Reason != dock.ReasonEntryUnresolved {
		t.Fatalf("condition = %+v, want %s", condition, dock.ReasonEntryUnresolved)
	}
}

// TestWrite__MovesTheObservedGeneration proves a round after the spec changed
// stores the new generation and not the one it observed before.
func TestWrite__MovesTheObservedGeneration(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1), lifecycleApplication("media", app.PhaseReady))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})

	roundEntry(t, controller, "desktop")
	first := storedEntry(t, client, "desktop")
	observed, _, err := unstructured.NestedInt64(first.Object, "status", "observedGeneration")
	if err != nil {
		t.Fatalf("read the first observed generation: %v", err)
	}
	if observed != 1 {
		t.Fatalf("observedGeneration after the first round = %d, want 1", observed)
	}

	// A spec change is what moves the generation on a real server. The fake
	// tracker does not bump it, so the fixture changes the spec and sets the
	// generation the API server would have written.
	changed := first.DeepCopy()
	changed.SetGeneration(2)
	if err := unstructured.SetNestedField(changed.Object, "renamed", "spec", "displayName"); err != nil {
		t.Fatalf("change the entry spec: %v", err)
	}
	resource := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(lifecycleNamespace)
	if _, err := resource.Update(context.Background(), changed, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("store the changed entry: %v", err)
	}

	roundEntry(t, controller, "desktop")
	stored := storedEntry(t, client, "desktop")
	observed, _, err = unstructured.NestedInt64(stored.Object, "status", "observedGeneration")
	if err != nil {
		t.Fatalf("read the observed generation: %v", err)
	}
	if observed != 2 {
		t.Fatalf("observedGeneration = %d, want the generation this round observed (2)", observed)
	}
	if condition := storedCondition(t, stored); condition.ObservedGeneration != 2 {
		t.Fatalf("condition observedGeneration = %d, want 2", condition.ObservedGeneration)
	}
}

// TestRemoveOfAGoneEntry__IsNotAnError proves removing an entry that is already
// gone is the state the round wanted and not a failure. The controller removes
// an entry whose application is gone, and swallows the NotFound the writer
// answers when the entry disappears between the controller's read and the
// writer's own read.
func TestRemoveOfAGoneEntry__IsNotAnError(t *testing.T) {
	t.Run("application gone removes the stored entry", func(t *testing.T) {
		client := lifecycleClient(lifecycleEntry("gone", "media", 1))
		controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})

		roundEntry(t, controller, "gone")

		if names := storedEntries(t, client); len(names) != 0 {
			t.Fatalf("entries stored = %v, want the entry removed", names)
		}
		if deletes := deleteActions(client, dock.EntryResource); deletes != 1 {
			t.Fatalf("delete actions = %d, want the writer's delete to run", deletes)
		}
	})

	t.Run("entry gone before the writer's read is not an error", func(t *testing.T) {
		client := lifecycleClient(lifecycleEntry("gone", "media", 1))
		controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
		resource := schema.GroupVersionResource{
			Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
		}
		reads := 0
		client.PrependReactor("get", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
			reads++
			if reads == 1 {
				return false, nil, nil
			}
			// The entry vanished after the controller read it; the writer's own
			// read is the NotFound the controller swallows.
			if err := client.Tracker().Delete(resource, lifecycleNamespace, "gone"); err != nil {
				return true, nil, err
			}
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "gone")
		})

		if _, err := controller.Reconcile(context.Background(), reconcile.Request{
			Kind: dock.EntryKind, Namespace: lifecycleNamespace, Name: "gone",
		}); err != nil {
			t.Fatalf("reconcile an entry that vanished before the delete: %v", err)
		}
		if reads != 2 {
			t.Fatalf("entry reads = %d, want the controller's and the writer's", reads)
		}
		if deletes := deleteActions(client, dock.EntryResource); deletes != 0 {
			t.Fatalf("delete actions = %d, want none for a vanished entry", deletes)
		}
		if names := storedEntries(t, client); len(names) != 0 {
			t.Fatalf("entries stored = %v, want the vanished entry gone", names)
		}
	})
}

// compile-time check that the fake client satisfies the interface the
// controller reads through.
var _ dynamic.Interface = (*dynamicfake.FakeDynamicClient)(nil)

// TestWriteAfterResolution__ClearsTheApplicationReference proves a resolved
// entry whose application named no longer resolves loses the reference the
// controller wrote, rather than keeping it because the test fake merged specs.
func TestWriteAfterResolution__ClearsTheApplicationReference(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1), lifecycleApplication("media", app.PhaseReady))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "desktop")
	resolved := storedEntry(t, client, "desktop")
	if !storedReferencePresent(t, resolved) {
		t.Fatal("a resolved round stored no application reference")
	}

	// The account edits the entry so it no longer names an application; the
	// next round writes the unresolved condition and must remove the reference.
	edited := resolved.DeepCopy()
	unstructured.RemoveNestedField(edited.Object, "spec", "application")
	resource := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(lifecycleNamespace)
	if _, err := resource.Update(context.Background(), edited, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("store the edited entry: %v", err)
	}

	roundEntry(t, controller, "desktop")
	stored := storedEntry(t, client, "desktop")
	if storedReferencePresent(t, stored) {
		t.Fatal("an unresolved round kept the old application reference")
	}
	if condition := storedCondition(t, stored); condition.Reason != dock.ReasonEntryUnresolved {
		t.Fatalf("condition = %+v, want %s", condition, dock.ReasonEntryUnresolved)
	}
}
