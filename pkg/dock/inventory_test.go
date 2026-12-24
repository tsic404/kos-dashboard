package dock_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/tsic404/kos-dashboard/pkg/dock"
	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/pkg/app"
	"github.com/tsic404/kosd/pkg/markers"
	"github.com/tsic404/kosd/pkg/write"
)

var inventoryEntryGVR = schema.GroupVersionResource{
	Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
}

var inventoryEntryGVK = schema.GroupVersionKind{
	Group: dock.APIGroup, Version: dock.EntryVersion, Kind: dock.EntryKind,
}

func inventoryQuery(requestID string) dock.InventoryRequest {
	return dock.InventoryRequest{
		RequestID:       requestID,
		InstallationUID: "install-uid",
		Namespace:       lifecycleNamespace,
		WriteFence: dock.InventoryFence{
			Epoch: "3",
			State: dock.InventoryFenceClosedDrained,
		},
	}
}

func inventoryReference(application, uid, resourceVersion string) map[string]any {
	return map[string]any{
		"group": api.Group, "kind": dock.ApplicationKind, "namespace": lifecycleNamespace,
		"name": application, "uid": uid, "resourceVersion": resourceVersion,
	}
}

func inventoryEntry(name, uid, resourceVersion string, spec map[string]any, labels, annotations map[string]string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dock.APIGroup + "/" + dock.EntryVersion,
		"kind":       dock.EntryKind,
		"metadata": map[string]any{
			"name": name, "namespace": lifecycleNamespace,
			"uid": uid, "resourceVersion": resourceVersion,
		},
	}}
	if spec != nil {
		object.Object["spec"] = spec
	}
	mergedLabels := map[string]string{markers.ManagedBy: write.ManagedByValue}
	for name, value := range labels {
		mergedLabels[name] = value
	}
	object.SetLabels(mergedLabels)
	if annotations != nil {
		object.SetAnnotations(annotations)
	}
	object.SetGeneration(1)
	return object
}

func inventoryFormal(name, uid, resourceVersion, application, applicationUID, applicationVersion string) *unstructured.Unstructured {
	return inventoryEntry(name, uid, resourceVersion, map[string]any{
		"application":    application,
		"owner":          "alice",
		"applicationRef": inventoryReference(application, applicationUID, applicationVersion),
	}, nil, nil)
}

func inventoryOwnerless(name, uid, resourceVersion string) *unstructured.Unstructured {
	return inventoryEntry(name, uid, resourceVersion, map[string]any{
		"application":    "media",
		"owner":          "   ",
		"applicationRef": completeReference("media"),
	}, nil, nil)
}

func inventoryLegacyReference(name, uid, resourceVersion string) *unstructured.Unstructured {
	return inventoryEntry(name, uid, resourceVersion, map[string]any{
		"application": "media",
		"owner":       "alice",
		"applicationRef": map[string]any{
			"group": api.Group, "kind": dock.ApplicationKind, "namespace": lifecycleNamespace, "name": "media",
		},
	}, nil, nil)
}

func inventoryPlaceholder(name, uid, resourceVersion string, labels, annotations map[string]string) *unstructured.Unstructured {
	return inventoryEntry(name, uid, resourceVersion, map[string]any{}, labels, annotations)
}

func runInventory(t *testing.T, client *dynamicfake.FakeDynamicClient, request dock.InventoryRequest) dock.InventoryResponse {
	t.Helper()
	controller := dock.NewController(dock.Config{Dynamic: client, Writer: lifecycleWriter(client)})
	return controller.Inventory(context.Background(), request)
}

type entryListCall struct {
	Call      int
	Limit     int64
	Continue  string
	Namespace string
}

// interceptEntryLists replaces the fake client's list with one that can observe
// pagination options and mutate the tracker or the returned page for one call.
func interceptEntryLists(client *dynamicfake.FakeDynamicClient, handle func(call entryListCall, list *unstructured.UnstructuredList) error) *[]entryListCall {
	calls := make([]entryListCall, 0)
	client.PrependReactor("list", dock.EntryResource, func(action clienttesting.Action) (bool, runtime.Object, error) {
		raw, err := client.Tracker().List(inventoryEntryGVR, inventoryEntryGVK, action.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		list, ok := raw.(*unstructured.UnstructuredList)
		if !ok {
			return true, nil, fmt.Errorf("unexpected list type %T", raw)
		}
		list = list.DeepCopy()
		call := entryListCall{Call: len(calls) + 1, Namespace: action.GetNamespace()}
		if concrete, ok := action.(clienttesting.ListActionImpl); ok {
			call.Limit = concrete.ListOptions.Limit
			call.Continue = concrete.ListOptions.Continue
		}
		calls = append(calls, call)
		if handle != nil {
			if err := handle(call, list); err != nil {
				return true, nil, err
			}
		}
		return true, list, nil
	})
	return &calls
}

func storedEntryExists(t *testing.T, client *dynamicfake.FakeDynamicClient, name string) bool {
	t.Helper()
	_, err := client.Resource(inventoryEntryGVR).Namespace(lifecycleNamespace).Get(context.Background(), name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false
	}
	if err != nil {
		t.Fatalf("read desktop entry %s: %v", name, err)
	}
	return true
}

func statusApplyNames(client *dynamicfake.FakeDynamicClient) []string {
	names := make([]string, 0)
	for _, action := range statusApplies(client) {
		names = append(names, action.GetName())
	}
	return names
}

func TestInventory__PassesWithSortedRetainedObjectsAndRemovesGoneTargets(t *testing.T) {
	stale := inventoryFormal("a-retained", "uid-a", "1", "media", "media-uid", "media-rv")
	stale.Object["status"] = map[string]any{"cleanupState": "legacy_unverifiable"}
	ownerless := inventoryOwnerless("b-legacy-owner", "uid-b", "2")
	legacyReference := inventoryLegacyReference("c-legacy-ref", "uid-c", "3")
	retained := inventoryFormal("z-retained", "uid-z", "4", "media", "media-uid", "media-rv")
	goneApplication := inventoryFormal("f-gone-app", "uid-f", "5", "ghost", "ghost-uid", "ghost-rv")
	replacedApplication := inventoryFormal("g-old-app", "uid-g", "6", "media", "old-media-uid", "media-rv")
	removingApplication := inventoryFormal("h-removing-app", "uid-h", "7", "removing", "removing-uid", "removing-rv")
	failedLegacyPlaceholder := inventoryPlaceholder("d-placeholder-failed", "uid-d", "8",
		map[string]string{dock.PlaceholderLabel: "true"},
		map[string]string{dock.WriteOperationLabel: dock.WriteOperationRemoval, dock.WriteFailureAnnotation: "legacy_removal_forbidden"})
	failedGenericPlaceholder := inventoryPlaceholder("e-placeholder-generic", "uid-e", "9",
		map[string]string{"kos.tsic.top/placeholder": "true"},
		map[string]string{dock.WriteFailureAnnotation: "write_failed"})

	client := lifecycleClient(
		stale, ownerless, legacyReference, retained,
		goneApplication, replacedApplication, removingApplication,
		failedLegacyPlaceholder, failedGenericPlaceholder,
		lifecycleApplication("media", app.PhaseReady),
		deletingApplication("removing"),
	)
	response := runInventory(t, client, inventoryQuery("Q1"))

	if response.GateState != dock.InventoryGatePassed {
		t.Fatalf("gateState = %q reason %v, want passed", response.GateState, response.ReasonCode)
	}
	if response.RequestID != "Q1" || response.InstallationUID != "install-uid" ||
		response.Namespace != lifecycleNamespace || response.FenceEpoch != "3" {
		t.Fatalf("response echo = %+v, want request identity", response)
	}
	if response.InventoryRevision == "" {
		t.Fatal("inventoryRevision is empty")
	}
	if response.SnapshotResourceVersion == nil || *response.SnapshotResourceVersion == "" {
		t.Fatal("passed response carries no snapshotResourceVersion")
	}
	if response.ReasonCode != nil {
		t.Fatalf("reasonCode = %q, want null for passed", *response.ReasonCode)
	}

	wantOrder := []string{"uid-a", "uid-b", "uid-c", "uid-z"}
	if len(response.Objects) != len(wantOrder) {
		t.Fatalf("objects = %+v, want %d retained formal entries", response.Objects, len(wantOrder))
	}
	for index, object := range response.Objects {
		if object.UID != wantOrder[index] {
			t.Fatalf("objects[%d].uid = %q, want %q (sorted by UID)", index, object.UID, wantOrder[index])
		}
		if object.ResourceVersion == "" || object.Name == "" {
			t.Fatalf("objects[%d] = %+v, want complete identity", index, object)
		}
	}
	if response.Objects[0].CleanupState != nil || response.Objects[0].Owner == nil || *response.Objects[0].Owner != "alice" {
		t.Fatalf("stale classification was not cleared: %+v", response.Objects[0])
	}
	if response.Objects[0].ApplicationRef == nil || response.Objects[0].ApplicationRef.UID == nil ||
		*response.Objects[0].ApplicationRef.UID != "media-uid" {
		t.Fatalf("formal applicationRef = %+v, want the complete UID reference", response.Objects[0].ApplicationRef)
	}
	if response.Objects[1].CleanupState == nil || *response.Objects[1].CleanupState != dock.CleanupStateLegacyOwnerUnavailable {
		t.Fatalf("ownerless cleanupState = %v, want %s", response.Objects[1].CleanupState, dock.CleanupStateLegacyOwnerUnavailable)
	}
	if response.Objects[2].CleanupState == nil || *response.Objects[2].CleanupState != dock.CleanupStateLegacyUnverifiable {
		t.Fatalf("incomplete reference cleanupState = %v, want %s", response.Objects[2].CleanupState, dock.CleanupStateLegacyUnverifiable)
	}
	if response.Objects[2].ApplicationRef == nil || response.Objects[2].ApplicationRef.UID != nil ||
		response.Objects[2].ApplicationRef.ResourceVersion != nil {
		t.Fatalf("incomplete applicationRef = %+v, want null uid and resourceVersion", response.Objects[2].ApplicationRef)
	}

	for _, name := range []string{"f-gone-app", "g-old-app", "h-removing-app"} {
		if storedEntryExists(t, client, name) {
			t.Fatalf("entry %s is still stored after its application went away", name)
		}
	}
	for name, want := range map[string]struct{ uid, version string }{
		"f-gone-app":     {"uid-f", "5"},
		"g-old-app":      {"uid-g", "6"},
		"h-removing-app": {"uid-h", "7"},
	} {
		var found bool
		for _, action := range deleteActions(client, dock.EntryResource) {
			if action.GetName() != name {
				continue
			}
			found = true
			preconditions := action.GetDeleteOptions().Preconditions
			if preconditions == nil || preconditions.UID == nil || string(*preconditions.UID) != want.uid ||
				preconditions.ResourceVersion == nil || *preconditions.ResourceVersion != want.version {
				t.Fatalf("delete %s preconditions = %+v, want uid %s version %s", name, preconditions, want.uid, want.version)
			}
		}
		if !found {
			t.Fatalf("no named delete for %s", name)
		}
	}
	if deletes := deleteActions(client, dock.EntryResource); len(deletes) != 3 {
		t.Fatalf("delete actions = %d, want exactly the three gone-target entries", len(deletes))
	}
	for _, name := range statusApplyNames(client) {
		if name == "d-placeholder-failed" || name == "e-placeholder-generic" {
			t.Fatalf("controller wrote status on placeholder %s", name)
		}
	}
	for _, name := range []string{"d-placeholder-failed", "e-placeholder-generic"} {
		if !storedEntryExists(t, client, name) {
			t.Fatalf("placeholder %s was deleted", name)
		}
	}
	if _, found, err := unstructured.NestedMap(storedEntry(t, client, "d-placeholder-failed").Object, "status"); err != nil || found {
		t.Fatalf("failed placeholder status = found %v err %v, want none", found, err)
	}
	if cleanup := storedCleanupState(t, storedEntry(t, client, "a-retained")); cleanup != "" {
		t.Fatalf("a-retained cleanupState = %q, want cleared", cleanup)
	}
	if cleanup := storedCleanupState(t, storedEntry(t, client, "b-legacy-owner")); cleanup != dock.CleanupStateLegacyOwnerUnavailable {
		t.Fatalf("b-legacy-owner cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyOwnerUnavailable)
	}
	if cleanup := storedCleanupState(t, storedEntry(t, client, "c-legacy-ref")); cleanup != dock.CleanupStateLegacyUnverifiable {
		t.Fatalf("c-legacy-ref cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyUnverifiable)
	}
}

func TestInventory__PendingPlaceholderBlocksWithoutTouchingEntries(t *testing.T) {
	for name, labels := range map[string]map[string]string{
		"legacy-removal placeholder": {dock.PlaceholderLabel: "true"},
		"generic placeholder":        {"kos.tsic.top/placeholder": "true"},
	} {
		t.Run(name, func(t *testing.T) {
			formal := inventoryFormal("gone-entry", "uid-gone", "1", "ghost", "ghost-uid", "ghost-rv")
			placeholder := inventoryPlaceholder("pending-placeholder", "uid-placeholder", "2", labels,
				map[string]string{dock.WriteOperationLabel: dock.WriteOperationRemoval})
			client := lifecycleClient(formal, placeholder)
			response := runInventory(t, client, inventoryQuery("Q-pending"))

			if response.GateState != dock.InventoryGatePending ||
				response.ReasonCode == nil || *response.ReasonCode != dock.InventoryReasonPending ||
				response.SnapshotResourceVersion != nil {
				t.Fatalf("response = %+v, want pending with null snapshot", response)
			}
			if len(response.Objects) != 0 {
				t.Fatalf("pending response objects = %+v, want empty", response.Objects)
			}
			if len(deleteActions(client, dock.EntryResource)) != 0 || applyCount(client) != 0 {
				t.Fatalf("pending round wrote storage: deletes=%d applies=%d",
					len(deleteActions(client, dock.EntryResource)), applyCount(client))
			}
			if !storedEntryExists(t, client, "gone-entry") || !storedEntryExists(t, client, "pending-placeholder") {
				t.Fatal("pending round changed stored entries")
			}
			encoded, err := json.Marshal(response)
			if err != nil {
				t.Fatalf("marshal response: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if objects, ok := decoded["objects"].([]any); !ok || len(objects) != 0 {
				t.Fatalf("encoded objects = %#v, want []", decoded["objects"])
			}
			if decoded["snapshotResourceVersion"] != nil {
				t.Fatalf("encoded snapshotResourceVersion = %#v, want null", decoded["snapshotResourceVersion"])
			}
		})
	}
}

func TestInventory__FailedPlaceholdersAreExcludedAndDoNotBlock(t *testing.T) {
	retained := inventoryFormal("retained", "uid-retained", "1", "media", "media-uid", "media-rv")
	failedLegacy := inventoryPlaceholder("failed-legacy", "uid-failed-legacy", "2",
		map[string]string{dock.PlaceholderLabel: "true"},
		map[string]string{dock.WriteOperationLabel: dock.WriteOperationRemoval, dock.WriteFailureAnnotation: "failure"})
	failedGeneric := inventoryPlaceholder("failed-generic", "uid-failed-generic", "3",
		map[string]string{"kos.tsic.top/placeholder": "true"},
		map[string]string{dock.WriteFailureAnnotation: "failure"})
	client := lifecycleClient(retained, failedLegacy, failedGeneric, lifecycleApplication("media", app.PhaseReady))
	response := runInventory(t, client, inventoryQuery("Q-failed"))

	if response.GateState != dock.InventoryGatePassed {
		t.Fatalf("gateState = %q reason %v, want passed", response.GateState, response.ReasonCode)
	}
	if len(response.Objects) != 1 || response.Objects[0].Name != "retained" {
		t.Fatalf("objects = %+v, want only the formal entry", response.Objects)
	}
	if len(deleteActions(client, dock.EntryResource)) != 0 {
		t.Fatal("failed placeholders caused a delete")
	}
	for _, name := range statusApplyNames(client) {
		if name == "failed-legacy" || name == "failed-generic" {
			t.Fatalf("controller wrote status on failed placeholder %s", name)
		}
	}
}

// TestInventory__AmbiguousPlaceholderTerminalStateBlocks covers KOSD-C-128 /
// KOSD-C-138: only a non-empty write-failure without write-success marks a
// failed placeholder; blank failure or conflicting success/failure stays a
// pending placeholder that blocks the gate.
func TestInventory__AmbiguousPlaceholderTerminalStateBlocks(t *testing.T) {
	cases := map[string]map[string]string{
		"blank write-failure": {
			dock.WriteFailureAnnotation: "   ",
		},
		"write-success and write-failure together": {
			dock.WriteFailureAnnotation: "legacy_removal_forbidden",
			dock.WriteSuccessAnnotation: "true",
		},
		"write-success alone": {
			dock.WriteSuccessAnnotation: "true",
		},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			formal := inventoryFormal("gone-entry", "uid-gone", "1", "ghost", "ghost-uid", "ghost-rv")
			annotations := map[string]string{dock.WriteOperationLabel: dock.WriteOperationRemoval}
			for key, value := range extra {
				annotations[key] = value
			}
			placeholder := inventoryPlaceholder("legacy-removal-ambiguous", "uid-ambiguous", "2",
				map[string]string{dock.PlaceholderLabel: "true"}, annotations)
			client := lifecycleClient(formal, placeholder)
			response := runInventory(t, client, inventoryQuery("Q-ambiguous"))

			if response.GateState != dock.InventoryGatePending ||
				response.ReasonCode == nil || *response.ReasonCode != dock.InventoryReasonPending ||
				response.SnapshotResourceVersion != nil || len(response.Objects) != 0 {
				t.Fatalf("response = %+v, want pending with empty objects and null snapshot", response)
			}
			if applyCount(client) != 0 || len(deleteActions(client, dock.EntryResource)) != 0 {
				t.Fatalf("ambiguous placeholder round wrote storage: applies=%d deletes=%d",
					applyCount(client), len(deleteActions(client, dock.EntryResource)))
			}
			if !storedEntryExists(t, client, "gone-entry") || !storedEntryExists(t, client, "legacy-removal-ambiguous") {
				t.Fatal("ambiguous placeholder round changed stored entries")
			}
		})
	}
}

func TestInventory__ReadsEveryPageOfOneSnapshot(t *testing.T) {
	entries := []runtime.Object{
		inventoryEntry("p1", "uid-p1", "1", map[string]any{"owner": "   "}, nil, nil),
		inventoryEntry("p2", "uid-p2", "2", map[string]any{"owner": "   "}, nil, nil),
		inventoryEntry("p3", "uid-p3", "3", map[string]any{"owner": "   "}, nil, nil),
	}
	client := lifecycleClient(entries...)
	calls := interceptEntryLists(client, func(call entryListCall, list *unstructured.UnstructuredList) error {
		list.SetResourceVersion("77")
		if call.Continue == "" {
			if len(list.Items) > 2 {
				list.Items = list.Items[:2]
			}
			list.SetContinue("page-2")
			return nil
		}
		if len(list.Items) > 2 {
			list.Items = list.Items[2:]
		} else {
			list.Items = nil
		}
		list.SetContinue("")
		return nil
	})
	response := runInventory(t, client, inventoryQuery("Q-paged"))
	if response.GateState != dock.InventoryGatePassed {
		t.Fatalf("gateState = %q reason %v, want passed", response.GateState, response.ReasonCode)
	}
	if response.SnapshotResourceVersion == nil || *response.SnapshotResourceVersion != "77" {
		t.Fatalf("snapshotResourceVersion = %v, want 77 from the final page", response.SnapshotResourceVersion)
	}
	if len(response.Objects) != 3 {
		t.Fatalf("objects = %+v, want all three pages", response.Objects)
	}
	if len(*calls) != 4 {
		t.Fatalf("list calls = %d, want two pages for the initial and final lists", len(*calls))
	}
	wantContinue := []string{"", "page-2", "", "page-2"}
	for index, call := range *calls {
		if call.Limit != 500 {
			t.Fatalf("list call %d Limit = %d, want 500", index, call.Limit)
		}
		if call.Continue != wantContinue[index] {
			t.Fatalf("list call %d Continue = %q, want %q", index, call.Continue, wantContinue[index])
		}
	}

	t.Run("a page with another resourceVersion makes the round pending", func(t *testing.T) {
		client := lifecycleClient(entries...)
		interceptEntryLists(client, func(call entryListCall, list *unstructured.UnstructuredList) error {
			if call.Continue == "" {
				list.SetResourceVersion("77")
				list.SetContinue("page-2")
				return nil
			}
			list.SetResourceVersion("78")
			list.SetContinue("")
			return nil
		})
		response := runInventory(t, client, inventoryQuery("Q-mismatch"))
		if response.GateState != dock.InventoryGatePending || response.ReasonCode == nil ||
			*response.ReasonCode != dock.InventoryReasonPending {
			t.Fatalf("response = %+v, want pending on a page version mismatch", response)
		}
		if applyCount(client) != 0 || len(deleteActions(client, dock.EntryResource)) != 0 {
			t.Fatal("version mismatch wrote storage")
		}
	})
}

func TestInventory__ConcurrentChangesMakeTheRoundPending(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, client *dynamicfake.FakeDynamicClient, call entryListCall, list *unstructured.UnstructuredList)
	}{
		{
			name: "entry updated after the initial list",
			mutate: func(t *testing.T, client *dynamicfake.FakeDynamicClient, call entryListCall, _ *unstructured.UnstructuredList) {
				if call.Call != 1 {
					return
				}
				updateEntryVersion(t, client, "desktop", "99")
			},
		},
		{
			name: "entry removed after the initial list",
			mutate: func(t *testing.T, client *dynamicfake.FakeDynamicClient, call entryListCall, _ *unstructured.UnstructuredList) {
				if call.Call != 1 {
					return
				}
				if err := client.Tracker().Delete(inventoryEntryGVR, lifecycleNamespace, "desktop"); err != nil {
					t.Fatalf("delete tracked entry: %v", err)
				}
			},
		},
		{
			name: "same-name replacement after the initial list",
			mutate: func(t *testing.T, client *dynamicfake.FakeDynamicClient, call entryListCall, _ *unstructured.UnstructuredList) {
				if call.Call != 1 {
					return
				}
				replacement := inventoryFormal("desktop", "replacement-uid", "8", "media", "media-uid", "media-rv")
				if err := client.Tracker().Update(inventoryEntryGVR, replacement, lifecycleNamespace); err != nil {
					t.Fatalf("replace tracked entry: %v", err)
				}
			},
		},
		{
			name: "external entry appears before the final relist",
			mutate: func(t *testing.T, client *dynamicfake.FakeDynamicClient, call entryListCall, list *unstructured.UnstructuredList) {
				if call.Call != 2 {
					return
				}
				extra := inventoryEntry("external", "uid-external", "9", map[string]any{"owner": "   "}, nil, nil)
				if err := client.Tracker().Create(inventoryEntryGVR, extra, lifecycleNamespace); err != nil {
					t.Fatalf("create external entry: %v", err)
				}
				list.Items = append(list.Items, *extra)
			},
		},
		{
			name: "pending placeholder appears before the final relist",
			mutate: func(t *testing.T, client *dynamicfake.FakeDynamicClient, call entryListCall, list *unstructured.UnstructuredList) {
				if call.Call != 2 {
					return
				}
				placeholder := inventoryPlaceholder("late-placeholder", "uid-late", "9",
					map[string]string{dock.PlaceholderLabel: "true"}, nil)
				list.Items = append(list.Items, *placeholder)
			},
		},
		{
			name: "retained entry changes version before the final relist",
			mutate: func(t *testing.T, client *dynamicfake.FakeDynamicClient, call entryListCall, list *unstructured.UnstructuredList) {
				if call.Call != 2 {
					return
				}
				updateEntryVersion(t, client, "desktop", "88")
				for index := range list.Items {
					if list.Items[index].GetName() == "desktop" {
						list.Items[index].SetResourceVersion("88")
					}
				}
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			client := lifecycleClient(
				inventoryFormal("desktop", "uid-desktop", "7", "media", "media-uid", "media-rv"),
				lifecycleApplication("media", app.PhaseReady),
			)
			interceptEntryLists(client, func(call entryListCall, list *unstructured.UnstructuredList) error {
				test.mutate(t, client, call, list)
				return nil
			})
			response := runInventory(t, client, inventoryQuery("Q-concurrent"))
			if response.GateState != dock.InventoryGatePending || response.ReasonCode == nil ||
				*response.ReasonCode != dock.InventoryReasonPending {
				t.Fatalf("response = %+v, want pending", response)
			}
			for _, object := range response.Objects {
				t.Errorf("pending response carries object %+v", object)
			}
		})
	}
}

func TestInventory__UnreadableScopeIsSourceUnavailable(t *testing.T) {
	forbidden := apierrors.NewForbidden(
		schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "",
		errors.New("namespace is outside the approved readable scope"),
	)
	cases := []struct {
		name  string
		setup func(client *dynamicfake.FakeDynamicClient)
	}{
		{
			name: "list forbidden",
			setup: func(client *dynamicfake.FakeDynamicClient) {
				client.PrependReactor("list", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, forbidden
				})
			},
		},
		{
			name: "list not found",
			setup: func(client *dynamicfake.FakeDynamicClient) {
				client.PrependReactor("list", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: dock.APIGroup, Resource: dock.EntryResource}, "")
				})
			},
		},
		{
			name: "application read forbidden",
			setup: func(client *dynamicfake.FakeDynamicClient) {
				client.PrependReactor("get", "applications", func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, forbidden
				})
			},
		},
		{
			name: "delete forbidden",
			setup: func(client *dynamicfake.FakeDynamicClient) {
				client.PrependReactor("delete", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, forbidden
				})
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			client := lifecycleClient(
				inventoryFormal("desktop", "uid-desktop", "7", "ghost", "ghost-uid", "ghost-rv"),
			)
			test.setup(client)
			response := runInventory(t, client, inventoryQuery("Q-unreadable"))
			if response.GateState != dock.InventoryGateSourceUnavailable ||
				response.ReasonCode == nil || *response.ReasonCode != dock.InventoryReasonSourceUnavailable ||
				response.SnapshotResourceVersion != nil || len(response.Objects) != 0 {
				t.Fatalf("response = %+v, want source_unavailable with empty objects and null snapshot", response)
			}
		})
	}
}

func TestInventory__ListFailureIsPending(t *testing.T) {
	client := lifecycleClient(inventoryEntry("p1", "uid-p1", "1", map[string]any{"owner": "   "}, nil, nil))
	client.PrependReactor("list", dock.EntryResource, func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("storage temporarily unavailable")
	})
	response := runInventory(t, client, inventoryQuery("Q-failure"))
	if response.GateState != dock.InventoryGatePending ||
		response.ReasonCode == nil || *response.ReasonCode != dock.InventoryReasonPending ||
		response.SnapshotResourceVersion != nil || len(response.Objects) != 0 {
		t.Fatalf("response = %+v, want pending with empty objects and null snapshot", response)
	}
	if applyCount(client) != 0 || len(deleteActions(client, dock.EntryResource)) != 0 {
		t.Fatal("list failure wrote storage")
	}
}

func TestInventory__NormalizesMissingAndInvalidReferenceFields(t *testing.T) {
	invalidOwner := inventoryEntry("invalid-owner", "uid-1", "1", map[string]any{"owner": int64(42)}, nil, nil)
	nonObjectReference := inventoryEntry("non-object-ref", "uid-2", "2", map[string]any{
		"owner": "alice", "applicationRef": "not-an-object",
	}, nil, nil)
	partialReference := inventoryEntry("partial-ref", "uid-3", "3", map[string]any{
		"owner": "alice",
		"applicationRef": map[string]any{
			"group": api.Group, "kind": int64(7), "name": "media", "resourceVersion": int64(12),
		},
	}, nil, nil)
	client := lifecycleClient(invalidOwner, nonObjectReference, partialReference)
	response := runInventory(t, client, inventoryQuery("Q-normalize"))
	if response.GateState != dock.InventoryGatePassed {
		t.Fatalf("gateState = %q reason %v, want passed", response.GateState, response.ReasonCode)
	}
	if len(response.Objects) != 3 {
		t.Fatalf("objects = %+v, want three retained entries", response.Objects)
	}
	byUID := map[string]dock.InventoryObject{}
	for _, object := range response.Objects {
		byUID[object.UID] = object
	}
	if byUID["uid-1"].Owner != nil || byUID["uid-1"].ApplicationRef != nil ||
		byUID["uid-1"].CleanupState == nil || *byUID["uid-1"].CleanupState != dock.CleanupStateLegacyOwnerUnavailable {
		t.Fatalf("invalid owner object = %+v, want null owner/reference and owner_unavailable", byUID["uid-1"])
	}
	if byUID["uid-2"].Owner == nil || *byUID["uid-2"].Owner != "alice" ||
		byUID["uid-2"].ApplicationRef != nil ||
		byUID["uid-2"].CleanupState == nil || *byUID["uid-2"].CleanupState != dock.CleanupStateLegacyUnverifiable {
		t.Fatalf("non-object reference object = %+v, want null applicationRef and legacy_unverifiable", byUID["uid-2"])
	}
	ref := byUID["uid-3"].ApplicationRef
	if ref == nil {
		t.Fatalf("partial reference object = %+v, want an applicationRef object", byUID["uid-3"])
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	for _, key := range []string{
		"requestId", "installationUID", "namespace", "fenceEpoch", "gateState",
		"inventoryRevision", "snapshotResourceVersion", "reasonCode", "objects",
	} {
		if _, present := decoded[key]; !present {
			t.Fatalf("encoded response misses required key %q: %s", key, encoded)
		}
	}
	rawObjects, ok := decoded["objects"].([]any)
	if !ok || len(rawObjects) != 3 {
		t.Fatalf("encoded objects = %#v, want three", decoded["objects"])
	}
	for _, raw := range rawObjects {
		object, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("encoded object = %#v, want an object", raw)
		}
		for _, key := range []string{"uid", "resourceVersion", "name", "owner", "cleanupState", "applicationRef"} {
			if _, present := object[key]; !present {
				t.Fatalf("encoded object misses required key %q: %#v", key, object)
			}
		}
		if object["uid"] != "uid-3" {
			continue
		}
		rawRef, ok := object["applicationRef"].(map[string]any)
		if !ok || len(rawRef) != 6 {
			t.Fatalf("encoded applicationRef = %#v, want exactly six keys", object["applicationRef"])
		}
		if rawRef["group"] != api.Group || rawRef["name"] != "media" {
			t.Fatalf("encoded applicationRef strings = %#v, want group and name", rawRef)
		}
		for _, key := range []string{"kind", "namespace", "uid", "resourceVersion"} {
			if value, present := rawRef[key]; !present || value != nil {
				t.Fatalf("encoded applicationRef[%q] = %#v, want present null", key, value)
			}
		}
	}
}
