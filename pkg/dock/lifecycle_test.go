package dock_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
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

var applicationGVR = schema.GroupVersionResource{
	Group: api.Group, Version: v1beta1.Version, Resource: "applications",
}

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
		applicationGVR: dock.ApplicationKind + "List",
	}
}

// lifecycleClient builds the fake dynamic client the controller reads and
// writes through. The controller writes status only, so the fake server
// applies a status subresource patch and rejects any main-resource apply.
func lifecycleClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(lifecycleScheme(), lifecycleListKinds(), objects...)
	client.PrependReactor("patch", "*", statusApply(client.Tracker()))
	return client
}

// statusApply runs the controller's status-only apply against the fake
// tracker: only the status map changes, and an apply to the main resource is
// refused so a spec write cannot pass unnoticed.
func statusApply(tracker clienttesting.ObjectTracker) clienttesting.ReactionFunc {
	return func(action clienttesting.Action) (bool, runtime.Object, error) {
		patch, ok := action.(clienttesting.PatchAction)
		if !ok || patch.GetPatchType() != types.ApplyPatchType {
			return false, nil, nil
		}
		if patch.GetSubresource() != "status" {
			return true, nil, fmt.Errorf("unexpected apply to the desktop entry main resource")
		}
		decoder := json.NewDecoder(bytes.NewReader(patch.GetPatch()))
		decoder.UseNumber()
		document := &unstructured.Unstructured{Object: map[string]any{}}
		if err := decoder.Decode(&document.Object); err != nil {
			return true, nil, err
		}
		if _, found := document.Object["spec"]; found {
			return true, nil, fmt.Errorf("status apply carried a spec")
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
		status, found, err := unstructured.NestedMap(document.Object, "status")
		if err != nil {
			return true, nil, err
		}
		if found {
			if err := unstructured.SetNestedMap(current.Object, status, "status"); err != nil {
				return true, nil, err
			}
		} else {
			unstructured.RemoveNestedField(current.Object, "status")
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

// completeReference is the reference the fixed user write path stores for one
// application.
func completeReference(application string) map[string]any {
	return map[string]any{
		"group": api.Group, "kind": dock.ApplicationKind, "namespace": lifecycleNamespace,
		"name": application, "uid": application + "-uid", "resourceVersion": application + "-rv",
	}
}

// lifecycleEntryWith builds one stored entry around the given spec.
func lifecycleEntryWith(name string, generation int64, spec map[string]any) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dock.APIGroup + "/" + dock.EntryVersion,
		"kind":       dock.EntryKind,
		"metadata": map[string]any{
			"name": name, "namespace": lifecycleNamespace,
			"uid": name + "-uid", "resourceVersion": "7",
			"labels": map[string]any{markers.ManagedBy: write.ManagedByValue},
		},
		"spec": spec,
	}}
	object.SetGeneration(generation)
	return object
}

// lifecycleEntry builds one verified entry naming an application, as the fixed
// user write path stores it.
func lifecycleEntry(name, application string, generation int64) *unstructured.Unstructured {
	return lifecycleEntryWith(name, generation, map[string]any{
		"application":    application,
		"owner":          "alice",
		"applicationRef": completeReference(application),
	})
}

// lifecycleLegacyEntry builds an owned entry without a reference.
func lifecycleLegacyEntry(name, application string) *unstructured.Unstructured {
	return lifecycleEntryWith(name, 1, map[string]any{
		"application": application,
		"owner":       "alice",
	})
}

// lifecycleApplication builds one stored application in a phase.
func lifecycleApplication(name, phase string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": api.Group + "/" + v1beta1.Version,
		"kind":       dock.ApplicationKind,
		"metadata": map[string]any{
			"name": name, "namespace": lifecycleNamespace,
			"uid": name + "-uid", "resourceVersion": name + "-rv",
		},
		"status": map[string]any{"phase": phase},
	}}
}

// replacementApplication builds a same-name application with a new UID.
func replacementApplication(name, phase string) *unstructured.Unstructured {
	object := lifecycleApplication(name, phase)
	object.SetUID(types.UID(name + "-new-uid"))
	return object
}

// deletingApplication builds one application whose uninstall has started.
func deletingApplication(name string) *unstructured.Unstructured {
	object := lifecycleApplication(name, app.PhaseUninstalling)
	object.SetDeletionTimestamp(&metav1.Time{Time: metav1.Now().Add(-time.Minute)})
	return object
}

// statusApplies returns the status apply actions the fake client recorded.
func statusApplies(client *dynamicfake.FakeDynamicClient) []clienttesting.PatchAction {
	applies := make([]clienttesting.PatchAction, 0)
	for _, action := range client.Actions() {
		patch, ok := action.(clienttesting.PatchAction)
		if ok && patch.GetPatchType() == types.ApplyPatchType {
			applies = append(applies, patch)
		}
	}
	return applies
}

// applyCount counts the status applies the fake client recorded.
func applyCount(client *dynamicfake.FakeDynamicClient) int {
	return len(statusApplies(client))
}

// deleteActions returns the delete actions the fake client recorded for one
// resource.
func deleteActions(client *dynamicfake.FakeDynamicClient, resource string) []clienttesting.DeleteAction {
	deletes := make([]clienttesting.DeleteAction, 0)
	for _, action := range client.Actions() {
		deleted, ok := action.(clienttesting.DeleteAction)
		if ok && deleted.GetResource().Resource == resource {
			deletes = append(deletes, deleted)
		}
	}
	return deletes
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

// storedCleanupState reads status.cleanupState, empty when absent.
func storedCleanupState(t *testing.T, object *unstructured.Unstructured) string {
	t.Helper()
	cleanup, _, err := unstructured.NestedString(object.Object, "status", "cleanupState")
	if err != nil {
		t.Fatalf("read cleanupState of entry %s: %v", object.GetName(), err)
	}
	return cleanup
}

// storedReference reads the declarative reference the entry stores.
func storedReference(t *testing.T, object *unstructured.Unstructured) map[string]any {
	t.Helper()
	reference, found, err := unstructured.NestedMap(object.Object, "spec", "applicationRef")
	if err != nil || !found {
		t.Fatalf("entry %s carries no application reference: found %v err %v", object.GetName(), found, err)
	}
	return reference
}

// storedSpec reads one stored entry's spec.
func storedSpec(t *testing.T, object *unstructured.Unstructured) map[string]any {
	t.Helper()
	spec, found, err := unstructured.NestedMap(object.Object, "spec")
	if err != nil || !found {
		t.Fatalf("entry %s carries no spec: found %v err %v", object.GetName(), found, err)
	}
	return spec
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

// updateEntryVersion changes the stored entry's resource version the way a
// concurrent write would before a delete conflict.
func updateEntryVersion(t *testing.T, client *dynamicfake.FakeDynamicClient, name, version string) {
	t.Helper()
	resource := schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}
	raw, err := client.Tracker().Get(resource, lifecycleNamespace, name)
	if err != nil {
		t.Fatalf("read the tracked entry %s: %v", name, err)
	}
	object := raw.(*unstructured.Unstructured)
	object.SetResourceVersion(version)
	if err := client.Tracker().Update(resource, object, lifecycleNamespace); err != nil {
		t.Fatalf("update the tracked entry %s: %v", name, err)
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
// state of the referenced application instance: absent, going away, unusable
// and ready. The controller never rewrites the stored reference.
func TestReconcileEntryKind__ResolvesTheEntry(t *testing.T) {
	cases := []struct {
		name        string
		application *unstructured.Unstructured
		wantPresent bool
		wantStatus  metav1.ConditionStatus
		wantReason  string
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
			name:        "unusable application keeps the entry with its reason",
			application: lifecycleApplication("media", app.PhasePending),
			wantPresent: true,
			wantStatus:  metav1.ConditionFalse,
			wantReason:  dock.ReasonApplicationNotReady,
		},
		{
			name:        "ready application keeps the entry ready",
			application: lifecycleApplication("media", app.PhaseReady),
			wantPresent: true,
			wantStatus:  metav1.ConditionTrue,
			wantReason:  dock.ReasonEntryReady,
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
			if cleanup := storedCleanupState(t, stored); cleanup != "" {
				t.Fatalf("cleanupState = %q, want no legacy classification", cleanup)
			}
			reference := storedReference(t, stored)
			if reference["uid"] != "media-uid" || reference["resourceVersion"] != "media-rv" {
				t.Fatalf("stored reference = %v, want the pinned basis untouched", reference)
			}
			if spec := storedSpec(t, stored); spec["owner"] != "alice" || spec["application"] != "media" {
				t.Fatalf("stored spec = %v, want the user-written fields untouched", spec)
			}
		})
	}
}

// TestReconcileEntry__RemovesAnEntryWhoseApplicationWasReplaced checks UID
// matching: an entry bound to the old UID is removed when a same-name
// application carries a new UID, while an entry bound to the replacement stays.
func TestReconcileEntry__RemovesAnEntryWhoseApplicationWasReplaced(t *testing.T) {
	newReference := map[string]any{
		"group": api.Group, "kind": dock.ApplicationKind, "namespace": lifecycleNamespace,
		"name": "media", "uid": "media-new-uid", "resourceVersion": "media-rv",
	}
	newEntry := lifecycleEntryWith("new-desktop", 1, map[string]any{
		"application": "media", "owner": "alice", "applicationRef": newReference,
	})
	client := lifecycleClient(
		lifecycleEntry("old-desktop", "media", 1),
		newEntry,
		replacementApplication("media", app.PhaseReady),
	)
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})

	roundEntry(t, controller, "old-desktop")
	if names := storedEntries(t, client); len(names) != 1 || names[0] != "new-desktop" {
		t.Fatalf("entries stored = %v, want only the old-UID entry gone", names)
	}
	roundEntry(t, controller, "new-desktop")
	if condition := storedCondition(t, storedEntry(t, client, "new-desktop")); condition.Reason != dock.ReasonEntryReady {
		t.Fatalf("new-desktop condition = %+v, want %s", condition, dock.ReasonEntryReady)
	}
	if names := storedEntries(t, client); len(names) != 1 || names[0] != "new-desktop" {
		t.Fatalf("entries stored = %v, want the new-UID entry kept", names)
	}
}

// TestReconcileEntry__RetainsLegacyOwnerlessEntry checks that a missing or
// whitespace owner classifies the entry as legacy_owner_unavailable and never
// starts cleanup (ADR-059).
func TestReconcileEntry__RetainsLegacyOwnerlessEntry(t *testing.T) {
	for name, owner := range map[string]any{"missing": nil, "whitespace": "   ", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			spec := map[string]any{"application": "media"}
			if owner != nil {
				spec["owner"] = owner
			}
			client := lifecycleClient(lifecycleEntryWith("legacy", 1, spec))
			controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
			roundEntry(t, controller, "legacy")

			stored := storedEntry(t, client, "legacy")
			if cleanup := storedCleanupState(t, stored); cleanup != dock.CleanupStateLegacyOwnerUnavailable {
				t.Fatalf("cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyOwnerUnavailable)
			}
			if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
				t.Fatalf("delete actions = %d, want cleanup not attempted for a legacy entry", len(deletes))
			}
		})
	}
}

// TestReconcileEntry__RetainsEntryWithUnverifiableReference checks that an
// owned entry whose reference is incomplete or names another group, class or
// namespace is classified legacy_unverifiable and retained.
func TestReconcileEntry__RetainsEntryWithUnverifiableReference(t *testing.T) {
	base := func() map[string]any { return completeReference("media") }
	cases := map[string]func() map[string]any{
		"no reference": func() map[string]any { return nil },
		"missing uid": func() map[string]any {
			reference := base()
			delete(reference, "uid")
			return reference
		},
		"missing resource version": func() map[string]any {
			reference := base()
			delete(reference, "resourceVersion")
			return reference
		},
		"wrong group": func() map[string]any {
			reference := base()
			reference["group"] = "other.example.test"
			return reference
		},
		"wrong kind": func() map[string]any {
			reference := base()
			reference["kind"] = "Volume"
			return reference
		},
		"other namespace": func() map[string]any {
			reference := base()
			reference["namespace"] = "other"
			return reference
		},
		"display name diverges": func() map[string]any {
			return base()
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			spec := map[string]any{"application": "media", "owner": "alice"}
			if reference := build(); reference != nil {
				spec["applicationRef"] = reference
			}
			if name == "display name diverges" {
				spec["application"] = "other"
			}
			client := lifecycleClient(lifecycleEntryWith("legacy", 1, spec))
			controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
			roundEntry(t, controller, "legacy")

			stored := storedEntry(t, client, "legacy")
			if cleanup := storedCleanupState(t, stored); cleanup != dock.CleanupStateLegacyUnverifiable {
				t.Fatalf("cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyUnverifiable)
			}
			if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
				t.Fatalf("delete actions = %d, want no cleanup for a legacy entry", len(deletes))
			}
		})
	}
}

// TestReconcileEntry__RetainsEntryWhoseDisplayApplicationIsBlank proves a
// stored empty or whitespace-only spec.application is an inconsistent legacy
// value, not a usable display field: even when the referenced application is
// gone, the entry is classified legacy_unverifiable and never deleted
// (DASH-C-30, ADR-059).
func TestReconcileEntry__RetainsEntryWhoseDisplayApplicationIsBlank(t *testing.T) {
	for name, application := range map[string]string{"whitespace": "   ", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			entry := lifecycleEntryWith("legacy", 1, map[string]any{
				"application":    application,
				"owner":          "alice",
				"applicationRef": completeReference("media"),
			})
			// The referenced application is absent: the old permissive check
			// treated the entry as verified and deleted it.
			client := lifecycleClient(entry)
			controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
			roundEntry(t, controller, "legacy")

			stored := storedEntry(t, client, "legacy")
			if cleanup := storedCleanupState(t, stored); cleanup != dock.CleanupStateLegacyUnverifiable {
				t.Fatalf("cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyUnverifiable)
			}
			if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
				t.Fatalf("delete actions = %d, want no delete for an inconsistent display application", len(deletes))
			}
		})
	}
}

// TestReconcileEntry__ClearsLegacyClassificationWhenTheEntryBecomesVerifiable
// proves the static classification is recomputed from the authoritative stored
// fields: once owner and reference are complete, the stale cleanupState is
// cleared on the next status write.
func TestReconcileEntry__ClearsLegacyClassificationWhenTheEntryBecomesVerifiable(t *testing.T) {
	client := lifecycleClient(lifecycleLegacyEntry("desktop", "media"), lifecycleApplication("media", app.PhaseReady))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "desktop")
	if cleanup := storedCleanupState(t, storedEntry(t, client, "desktop")); cleanup != dock.CleanupStateLegacyUnverifiable {
		t.Fatalf("first cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyUnverifiable)
	}

	stored := storedEntry(t, client, "desktop")
	stored.SetGeneration(2)
	if err := unstructured.SetNestedMap(stored.Object, completeReference("media"), "spec", "applicationRef"); err != nil {
		t.Fatalf("add the reference: %v", err)
	}
	resource := schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}
	if _, err := client.Resource(resource).Namespace(lifecycleNamespace).Update(context.Background(), stored, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update the entry: %v", err)
	}

	roundEntry(t, controller, "desktop")
	after := storedEntry(t, client, "desktop")
	if cleanup := storedCleanupState(t, after); cleanup != "" {
		t.Fatalf("cleanupState after the repair = %q, want cleared", cleanup)
	}
	if condition := storedCondition(t, after); condition.Reason != dock.ReasonEntryReady {
		t.Fatalf("condition = %+v, want %s", condition, dock.ReasonEntryReady)
	}
}

// TestReconcileEntry__KeepsApplicationReadFailuresFromDeleting proves a failed
// or forbidden application read is not evidence for deletion: the entry stays
// and the round reports the error.
func TestReconcileEntry__KeepsApplicationReadFailuresFromDeleting(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1))
	client.PrependReactor("get", "applications", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: api.Group, Resource: "applications"}, "media", errors.New("denied"))
	})
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: dock.EntryKind, Namespace: lifecycleNamespace, Name: "desktop",
	}); err == nil {
		t.Fatal("a forbidden application read produced a successful round")
	}
	if names := storedEntries(t, client); len(names) != 1 {
		t.Fatalf("entries stored = %v, want the entry kept while the read failed", names)
	}
	if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
		t.Fatalf("delete actions = %d, want none from a failed application read", len(deletes))
	}
}

// TestReconcileLegacyEntry__PersistsClassificationWhenApplicationReadFails
// proves a legacy entry's static cleanup classification is written even when
// the application source is temporarily unreadable; the round still reports
// the read failure and never deletes the entry.
func TestReconcileLegacyEntry__PersistsClassificationWhenApplicationReadFails(t *testing.T) {
	client := lifecycleClient(lifecycleLegacyEntry("legacy", "media"))
	client.PrependReactor("get", "applications", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: api.Group, Resource: "applications"}, "media", errors.New("denied"))
	})
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: dock.EntryKind, Namespace: lifecycleNamespace, Name: "legacy",
	}); err == nil {
		t.Fatal("an unreadable application produced a successful legacy round")
	}
	stored := storedEntry(t, client, "legacy")
	if cleanup := storedCleanupState(t, stored); cleanup != dock.CleanupStateLegacyUnverifiable {
		t.Fatalf("cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyUnverifiable)
	}
	if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
		t.Fatalf("delete actions = %d, want none", len(deletes))
	}
}

// TestStatusWrite__NeverCarriesSpec checks that every status round writes the
// status subresource alone: the user-written spec, including the pinned
// reference's UID and version, stays byte-for-byte as stored (DASH-C-30).
func TestStatusWrite__NeverCarriesSpec(t *testing.T) {
	entry := lifecycleEntry("desktop", "media", 1)
	if err := unstructured.SetNestedField(entry.Object, "keep-me", "spec", "displayName"); err != nil {
		t.Fatalf("set the display name: %v", err)
	}
	before := entry.DeepCopy()
	client := lifecycleClient(entry, lifecycleApplication("media", app.PhaseReady))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "desktop")

	applies := statusApplies(client)
	if len(applies) != 1 {
		t.Fatalf("status applies = %d, want one", len(applies))
	}
	for _, patch := range applies {
		if patch.GetSubresource() != "status" {
			t.Fatalf("apply subresource = %q, want status", patch.GetSubresource())
		}
		if bytes.Contains(patch.GetPatch(), []byte(`"spec"`)) {
			t.Fatalf("status apply carried a spec: %s", patch.GetPatch())
		}
	}
	stored := storedEntry(t, client, "desktop")
	if got, want := stored.Object["spec"], before.Object["spec"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("stored spec = %v, want %v", got, want)
	}
}

// TestReconcileEntryWithUnreadableSpec__WritesEntryUnresolved proves an entry
// whose spec the controller cannot decode is kept and marked unresolved while
// its cleanup classification stays empty.
func TestReconcileEntryWithUnreadableSpec__WritesEntryUnresolved(t *testing.T) {
	entry := lifecycleEntry("broken", "media", 1)
	if err := unstructured.SetNestedField(entry.Object, "not-a-number", "spec", "order"); err != nil {
		t.Fatalf("break the spec: %v", err)
	}
	client := lifecycleClient(entry, lifecycleApplication("media", app.PhaseReady))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "broken")
	stored := storedEntry(t, client, "broken")
	condition := storedCondition(t, stored)
	if condition.Status != metav1.ConditionFalse || condition.Reason != dock.ReasonEntryUnresolved {
		t.Fatalf("condition = %+v, want False %s", condition, dock.ReasonEntryUnresolved)
	}
	if cleanup := storedCleanupState(t, stored); cleanup != "" {
		t.Fatalf("cleanupState = %q, want empty for a complete reference", cleanup)
	}
}

// TestReconcileEntryWithoutApplication__WritesEntryUnresolved proves an entry
// that names no application is kept and marked unresolved.
func TestReconcileEntryWithoutApplication__WritesEntryUnresolved(t *testing.T) {
	client := lifecycleClient()
	resource := client.Resource(schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}).Namespace(lifecycleNamespace)
	entry := lifecycleEntryWith("bare", 1, map[string]any{"displayName": "bare"})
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
	if cleanup := storedCleanupState(t, stored); cleanup != dock.CleanupStateLegacyOwnerUnavailable {
		t.Fatalf("cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyOwnerUnavailable)
	}
	if _, found, err := unstructured.NestedMap(stored.Object, "spec", "applicationRef"); err != nil || found {
		t.Fatalf("a round that names no application registered a reference: found %v err %v", found, err)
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
// stored entry, so an entry whose verified application is gone is removed
// before the class is served again.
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

// placeholderEntry builds one stored placeholder with the given marker labels
// and annotations.
func placeholderEntry(name string, spec map[string]any, labels, annotations map[string]string) *unstructured.Unstructured {
	object := lifecycleEntryWith(name, 1, spec)
	merged := map[string]string{markers.ManagedBy: write.ManagedByValue}
	for key, value := range labels {
		merged[key] = value
	}
	object.SetLabels(merged)
	if annotations != nil {
		object.SetAnnotations(annotations)
	}
	return object
}

// TestReconcileEntry__SkipsEveryPlaceholder proves the lifecycle round neither
// classifies nor deletes a pending, failed or ambiguous placeholder even when
// its empty spec and reference would otherwise make it a cleanup candidate
// (KOSD-C-128, KOSD-C-138).
func TestReconcileEntry__SkipsEveryPlaceholder(t *testing.T) {
	cases := map[string]struct {
		labels      map[string]string
		annotations map[string]string
	}{
		"pending legacy-removal placeholder": {
			labels:      map[string]string{dock.PlaceholderLabel: "true"},
			annotations: map[string]string{dock.WriteOperationLabel: dock.WriteOperationRemoval},
		},
		"failed legacy-removal placeholder": {
			labels: map[string]string{dock.PlaceholderLabel: "true"},
			annotations: map[string]string{
				dock.WriteOperationLabel:    dock.WriteOperationRemoval,
				dock.WriteFailureAnnotation: "legacy_removal_forbidden",
			},
		},
		"generic pending placeholder": {
			labels: map[string]string{"kos.tsic.top/placeholder": "true"},
		},
		"generic failed placeholder": {
			labels:      map[string]string{"kos.tsic.top/placeholder": "true"},
			annotations: map[string]string{dock.WriteFailureAnnotation: "write_failed"},
		},
		"blank failure annotation": {
			labels:      map[string]string{dock.PlaceholderLabel: "true"},
			annotations: map[string]string{dock.WriteFailureAnnotation: "   "},
		},
		"success and failure annotations together": {
			labels: map[string]string{dock.PlaceholderLabel: "true"},
			annotations: map[string]string{
				dock.WriteFailureAnnotation: "legacy_removal_forbidden",
				dock.WriteSuccessAnnotation: "true",
			},
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			spec := map[string]any{
				"application": "gone", "owner": "alice",
				"applicationRef": completeReference("gone"),
			}
			placeholder := placeholderEntry("legacy-removal-0001", spec, test.labels, test.annotations)
			client := lifecycleClient(placeholder)
			controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
			roundEntry(t, controller, "legacy-removal-0001")

			if applyCount(client) != 0 {
				t.Fatalf("placeholder reconcile wrote status %d times, want none", applyCount(client))
			}
			if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
				t.Fatalf("placeholder reconcile issued %d deletes, want none", len(deletes))
			}
			stored := storedEntry(t, client, "legacy-removal-0001")
			if _, found, err := unstructured.NestedMap(stored.Object, "status"); err != nil || found {
				t.Fatalf("placeholder status = found %v err %v, want none", found, err)
			}
		})
	}
}

// TestReconcileApplicationKind__SkipsPlaceholders proves an application round
// still reconciles formal entries while skipping every placeholder that names
// the same application.
func TestReconcileApplicationKind__SkipsPlaceholders(t *testing.T) {
	spec := map[string]any{
		"application": "media", "owner": "alice",
		"applicationRef": completeReference("media"),
	}
	pending := placeholderEntry("legacy-removal-0002", spec,
		map[string]string{dock.PlaceholderLabel: "true"},
		map[string]string{dock.WriteOperationLabel: dock.WriteOperationRemoval})
	failed := placeholderEntry("legacy-removal-0003", spec,
		map[string]string{dock.PlaceholderLabel: "true"},
		map[string]string{
			dock.WriteOperationLabel:    dock.WriteOperationRemoval,
			dock.WriteFailureAnnotation: "legacy_removal_forbidden",
		})
	client := lifecycleClient(
		lifecycleEntry("desktop", "media", 1),
		pending,
		failed,
		lifecycleApplication("media", app.PhaseReady),
	)
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundApplication(t, controller, "media")

	if condition := storedCondition(t, storedEntry(t, client, "desktop")); condition.Reason != dock.ReasonEntryReady {
		t.Fatalf("formal entry condition = %+v, want %s", condition, dock.ReasonEntryReady)
	}
	for _, name := range []string{"legacy-removal-0002", "legacy-removal-0003"} {
		stored := storedEntry(t, client, name)
		if _, found, err := unstructured.NestedMap(stored.Object, "status"); err != nil || found {
			t.Fatalf("placeholder %s status = found %v err %v, want none", name, found, err)
		}
	}
	for _, action := range statusApplies(client) {
		if action.GetName() != "desktop" {
			t.Fatalf("application round wrote status on %s, want only the formal entry", action.GetName())
		}
	}
	if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
		t.Fatalf("application round issued %d deletes, want none", len(deletes))
	}
}

// TestSync__SkipsPlaceholders proves a full sweep removes formal entries whose
// application is gone while leaving placeholders untouched.
func TestSync__SkipsPlaceholders(t *testing.T) {
	pending := placeholderEntry("legacy-removal-0004", map[string]any{},
		map[string]string{dock.PlaceholderLabel: "true"},
		map[string]string{dock.WriteOperationLabel: dock.WriteOperationRemoval})
	failed := placeholderEntry("legacy-removal-0005", map[string]any{},
		map[string]string{"kos.tsic.top/placeholder": "true"},
		map[string]string{dock.WriteFailureAnnotation: "write_failed"})
	client := lifecycleClient(
		lifecycleEntry("stale", "gone", 1),
		lifecycleEntry("kept", "media", 1),
		pending,
		failed,
		lifecycleApplication("media", app.PhaseReady),
	)
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if err := controller.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}

	stored := map[string]bool{}
	for _, name := range storedEntries(t, client) {
		stored[name] = true
	}
	if stored["stale"] {
		t.Fatal("sync kept the formal entry whose application is gone")
	}
	for _, name := range []string{"kept", "legacy-removal-0004", "legacy-removal-0005"} {
		if !stored[name] {
			t.Fatalf("sync removed %s, want it kept", name)
		}
	}
	if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 1 || deletes[0].GetName() != "stale" {
		t.Fatalf("sync deletes = %+v, want only the stale formal entry", deletes)
	}
	for _, action := range statusApplies(client) {
		if action.GetName() == "legacy-removal-0004" || action.GetName() == "legacy-removal-0005" {
			t.Fatalf("sync wrote status on placeholder %s", action.GetName())
		}
	}
	for _, name := range []string{"legacy-removal-0004", "legacy-removal-0005"} {
		if _, found, err := unstructured.NestedMap(storedEntry(t, client, name).Object, "status"); err != nil || found {
			t.Fatalf("placeholder %s status = found %v err %v, want none", name, found, err)
		}
	}
}

// TestWriteAfterAnUnchangedRound__WritesNothing proves a round that observed
// what the entry already says takes the short-circuit: no apply reaches the
// cluster, because a write would only move the resource version (C-06).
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

	changed := first.DeepCopy()
	changed.SetGeneration(2)
	if err := unstructured.SetNestedField(changed.Object, "renamed", "spec", "displayName"); err != nil {
		t.Fatalf("change the entry spec: %v", err)
	}
	resource := schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}
	if _, err := client.Resource(resource).Namespace(lifecycleNamespace).Update(context.Background(), changed, metav1.UpdateOptions{}); err != nil {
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

// TestRemoveEntry__CarriesUIDAndResourceVersionPreconditions proves the delete
// request names the entry's own UID and resourceVersion (KOSD-C-107).
func TestRemoveEntry__CarriesUIDAndResourceVersionPreconditions(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1))
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "desktop")

	deletes := deleteActions(client, dock.EntryResource)
	if len(deletes) != 1 {
		t.Fatalf("delete actions = %d, want one", len(deletes))
	}
	options := deletes[0].GetDeleteOptions()
	if options.Preconditions == nil || options.Preconditions.UID == nil || options.Preconditions.ResourceVersion == nil {
		t.Fatalf("delete preconditions = %+v, want UID and resourceVersion", options.Preconditions)
	}
	if string(*options.Preconditions.UID) != "desktop-uid" || *options.Preconditions.ResourceVersion != "7" {
		t.Fatalf("delete preconditions = UID %q resourceVersion %q, want desktop-uid and 7",
			*options.Preconditions.UID, *options.Preconditions.ResourceVersion)
	}
	if names := storedEntries(t, client); len(names) != 0 {
		t.Fatalf("entries stored = %v, want the entry removed", names)
	}
}

// TestRemoveEntry__RefusesWithoutEntryIdentity proves an entry without a UID
// or resourceVersion never reaches the delete call: a conditional delete
// cannot be built from stale or missing identity.
func TestRemoveEntry__RefusesWithoutEntryIdentity(t *testing.T) {
	entry := lifecycleEntry("desktop", "media", 1)
	entry.SetUID("")
	client := lifecycleClient(entry)
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: dock.EntryKind, Namespace: lifecycleNamespace, Name: "desktop",
	}); err == nil {
		t.Fatal("an entry without a UID was deleted")
	}
	if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 0 {
		t.Fatalf("delete actions = %d, want none without preconditions", len(deletes))
	}
}

// TestRemoveEntry__TreatsADeleteForbiddenAsAFailure proves a refused delete is
// not success: the entry stays stored and the round reports the error.
func TestRemoveEntry__TreatsADeleteForbiddenAsAFailure(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1))
	client.PrependReactor("delete", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "desktop", errors.New("denied"))
	})
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: dock.EntryKind, Namespace: lifecycleNamespace, Name: "desktop",
	}); err == nil {
		t.Fatal("a forbidden delete produced a successful round")
	}
	if names := storedEntries(t, client); len(names) != 1 {
		t.Fatalf("entries stored = %v, want the entry kept after a forbidden delete", names)
	}
}

// TestRemoveEntry__TreatsAnUnconfirmedRemovalAsAFailure proves an accepted
// delete only succeeds after a readback confirms the entry left storage
// (DASH-C-30).
func TestRemoveEntry__TreatsAnUnconfirmedRemovalAsAFailure(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1))
	client.PrependReactor("delete", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
		// The delete is accepted but the object remains in storage.
		return true, nil, nil
	})
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	if _, err := controller.Reconcile(context.Background(), reconcile.Request{
		Kind: dock.EntryKind, Namespace: lifecycleNamespace, Name: "desktop",
	}); err == nil {
		t.Fatal("an unconfirmed removal produced a successful round")
	}
	if names := storedEntries(t, client); len(names) != 1 {
		t.Fatalf("entries stored = %v, want the entry still stored", names)
	}
}

// TestRemoveEntry__ConvergesWhenTheEntryIsAlreadyGone proves a delete that
// answers NotFound is the desired end state and not an error. The fixture drops
// the object between the controller's read and the named conditional delete, so
// the case also proves the round rechecks storage instead of trusting the
// delete answer.
func TestRemoveEntry__ConvergesWhenTheEntryIsAlreadyGone(t *testing.T) {
	client := lifecycleClient(lifecycleEntry("desktop", "media", 1))
	resource := schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}
	client.PrependReactor("delete", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
		if err := client.Tracker().Delete(resource, lifecycleNamespace, "desktop"); err != nil {
			return true, nil, err
		}
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "desktop")
	})
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	roundEntry(t, controller, "desktop")

	deletes := deleteActions(client, dock.EntryResource)
	if len(deletes) != 1 {
		t.Fatalf("delete actions = %d, want one named delete request", len(deletes))
	}
	options := deletes[0].GetDeleteOptions()
	if options.Preconditions == nil ||
		options.Preconditions.UID == nil || *options.Preconditions.UID != "desktop-uid" ||
		options.Preconditions.ResourceVersion == nil || *options.Preconditions.ResourceVersion != "7" {
		t.Fatalf("delete preconditions = %+v, want the entry UID and resourceVersion", options)
	}
	if names := storedEntries(t, client); len(names) != 0 {
		t.Fatalf("entries stored = %v, want the vanished entry gone", names)
	}
	if _, err := client.Resource(resource).Namespace(lifecycleNamespace).Get(context.Background(), "desktop", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("readback after the round = %v, want NotFound", err)
	}
}

// TestRemoveEntry__ReReadsTheEntryAndTargetAfterAConflict proves a delete
// conflict re-reads the entry and re-verifies the target before acting again:
// the retry carries the fresh resourceVersion, and a target that is no longer
// deletable keeps the entry.
func TestRemoveEntry__ReReadsTheEntryAndTargetAfterAConflict(t *testing.T) {
	t.Run("the retry uses the fresh resource version", func(t *testing.T) {
		client := lifecycleClient(lifecycleEntry("desktop", "media", 1))
		attempts := 0
		client.PrependReactor("delete", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
			attempts++
			if attempts == 1 {
				updateEntryVersion(t, client, "desktop", "8")
				return true, nil, apierrors.NewConflict(schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "desktop", errors.New("stale"))
			}
			return false, nil, nil
		})
		controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
		roundEntry(t, controller, "desktop")

		deletes := deleteActions(client, dock.EntryResource)
		if len(deletes) != 2 {
			t.Fatalf("delete actions = %d, want two attempts", len(deletes))
		}
		first := deletes[0].GetDeleteOptions().Preconditions
		second := deletes[1].GetDeleteOptions().Preconditions
		if first == nil || second == nil || *first.ResourceVersion != "7" || *second.ResourceVersion != "8" {
			t.Fatalf("resourceVersion preconditions = %+v then %+v, want 7 then 8", first, second)
		}
	})

	t.Run("a target that is no longer deleting keeps the entry", func(t *testing.T) {
		client := lifecycleClient(lifecycleEntry("desktop", "media", 1), deletingApplication("media"))
		client.PrependReactor("delete", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
			raw, err := client.Tracker().Get(applicationGVR, lifecycleNamespace, "media")
			if err != nil {
				return true, nil, err
			}
			application := raw.(*unstructured.Unstructured)
			unstructured.RemoveNestedField(application.Object, "metadata", "deletionTimestamp")
			if err := unstructured.SetNestedField(application.Object, app.PhaseReady, "status", "phase"); err != nil {
				return true, nil, err
			}
			if err := client.Tracker().Update(applicationGVR, application, lifecycleNamespace); err != nil {
				return true, nil, err
			}
			return true, nil, apierrors.NewConflict(schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "desktop", errors.New("stale"))
		})
		controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
		roundEntry(t, controller, "desktop")

		if names := storedEntries(t, client); len(names) != 1 {
			t.Fatalf("entries stored = %v, want the entry kept after re-verifying a live target", names)
		}
		if condition := storedCondition(t, storedEntry(t, client, "desktop")); condition.Reason != dock.ReasonEntryReady {
			t.Fatalf("condition = %+v, want %s after re-verifying the target", condition, dock.ReasonEntryReady)
		}
		if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 1 {
			t.Fatalf("delete actions = %d, want one attempt", len(deletes))
		}
	})

	t.Run("the entry disappearing during the conflict converges", func(t *testing.T) {
		client := lifecycleClient(lifecycleEntry("desktop", "media", 1))
		client.PrependReactor("delete", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
			resource := schema.GroupVersionResource{
				Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
			}
			if err := client.Tracker().Delete(resource, lifecycleNamespace, "desktop"); err != nil {
				return true, nil, err
			}
			return true, nil, apierrors.NewConflict(schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "desktop", errors.New("stale"))
		})
		controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
		roundEntry(t, controller, "desktop")
		if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 1 {
			t.Fatalf("delete actions = %d, want the retry to stop once the entry is gone", len(deletes))
		}
	})
}

// compile-time check that the fake client satisfies the interface the
// controller reads through.
var _ dynamic.Interface = (*dynamicfake.FakeDynamicClient)(nil)
