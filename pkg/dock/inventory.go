package dock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// InventoryPath is the private mTLS HTTPS 8443 endpoint the desktop-entry
// controller serves for KOSD-C-128 inventory queries.
const InventoryPath = "/internal/v1/desktop-entry/inventory:query"

// The gate states and reason codes KOSD-C-128 freezes for one inventory answer.
const (
	InventoryGatePending           = "pending"
	InventoryGatePassed            = "passed"
	InventoryGateSourceUnavailable = "source_unavailable"
)

const (
	InventoryReasonPending           = "inventory_pending"
	InventoryReasonSourceUnavailable = "source_unavailable"
)

// The fence state and placeholder markers the internal query and raw listing
// carry (KOSD-C-13, KOSD-C-128, KOSD-C-138).
const (
	InventoryFenceClosedDrained = "closed_drained"
	// PlaceholderLabel marks the legacy-removal placeholder KOSD-C-138 creates
	// under the executor identity; the ordinary KOSD-C-13 placeholder uses
	// plainPlaceholderLabel.
	PlaceholderLabel       = "kos.tsic.top/write-placeholder"
	plainPlaceholderLabel  = "kos.tsic.top/placeholder"
	WriteOperationLabel    = "kos.tsic.top/write-operation"
	WriteOperationRemoval  = "legacy-removal"
	WriteFailureAnnotation = "kos.tsic.top/write-failure"
	WriteSuccessAnnotation = "kos.tsic.top/write-success"
	inventoryListLimit     = 500
	inventoryMaxPages      = 1000
)

// InventoryFence is the writeFence member of one KOSD-C-128 query.
type InventoryFence struct {
	Epoch               string  `json:"epoch"`
	State               string  `json:"state"`
	PreviousOpenedEpoch *string `json:"previousOpenedEpoch"`
}

// InventoryRequest is the KOSD-C-128 internal query body.
type InventoryRequest struct {
	RequestID       string         `json:"requestId"`
	InstallationUID string         `json:"installationUID"`
	Namespace       string         `json:"namespace"`
	WriteFence      InventoryFence `json:"writeFence"`
}

// InventoryRef is the six-key applicationRef of one retained formal entry.
type InventoryRef struct {
	Group           *string `json:"group"`
	Kind            *string `json:"kind"`
	Namespace       *string `json:"namespace"`
	Name            *string `json:"name"`
	UID             *string `json:"uid"`
	ResourceVersion *string `json:"resourceVersion"`
}

// InventoryObject is one retained formal entry in the final snapshot.
type InventoryObject struct {
	UID             string        `json:"uid"`
	ResourceVersion string        `json:"resourceVersion"`
	Name            string        `json:"name"`
	Owner           *string       `json:"owner"`
	CleanupState    *string       `json:"cleanupState"`
	ApplicationRef  *InventoryRef `json:"applicationRef"`
}

// InventoryResponse is the KOSD-C-128 internal query answer.
type InventoryResponse struct {
	RequestID               string            `json:"requestId"`
	InstallationUID         string            `json:"installationUID"`
	Namespace               string            `json:"namespace"`
	FenceEpoch              string            `json:"fenceEpoch"`
	GateState               string            `json:"gateState"`
	InventoryRevision       string            `json:"inventoryRevision"`
	SnapshotResourceVersion *string           `json:"snapshotResourceVersion"`
	ReasonCode              *string           `json:"reasonCode"`
	Objects                 []InventoryObject `json:"objects"`
}

type inventoryListState int

const (
	inventoryListOK inventoryListState = iota
	inventoryListUnreadable
	inventoryListFailed
)

type inventoryLookup int

const (
	inventoryLookupPresent inventoryLookup = iota
	inventoryLookupGone
	inventoryLookupUnavailable
	inventoryLookupPending
)

// inventoryRevisionCounter keeps each round's inventoryRevision distinct even
// when the clock is coarse.
var inventoryRevisionCounter atomic.Uint64

// Inventory runs one KOSD-C-128 inventory round for a closed, drained fence.
// It classifies and cleans the namespace's formal entries, then requires a
// fresh final full listing whose formal UID and resourceVersion set exactly
// equals the entries this round retained and read back, with no pending
// placeholder. It never writes or deletes placeholders and re-reads every
// decision from storage. The caller validates the request fields and fence
// state before invoking it.
//
// The controller rechecks the current installation approval on every query
// through its live API permissions: a list, read or delete outside the
// granted scope fails with Forbidden and yields source_unavailable. The
// trusted entry separately verifies the installation UID and registration.
func (c *Controller) Inventory(ctx context.Context, request InventoryRequest) InventoryResponse {
	response := InventoryResponse{
		RequestID:         request.RequestID,
		InstallationUID:   request.InstallationUID,
		Namespace:         request.Namespace,
		FenceEpoch:        request.WriteFence.Epoch,
		InventoryRevision: newInventoryRevision(),
		Objects:           []InventoryObject{},
	}
	pending := func() InventoryResponse {
		reason := InventoryReasonPending
		response.GateState = InventoryGatePending
		response.SnapshotResourceVersion = nil
		response.ReasonCode = &reason
		response.Objects = []InventoryObject{}
		return response
	}
	sourceUnavailable := func() InventoryResponse {
		reason := InventoryReasonSourceUnavailable
		response.GateState = InventoryGateSourceUnavailable
		response.SnapshotResourceVersion = nil
		response.ReasonCode = &reason
		response.Objects = []InventoryObject{}
		return response
	}

	initial, _, state := c.listEntries(ctx, request.Namespace)
	if state == inventoryListUnreadable {
		return sourceUnavailable()
	}
	if state != inventoryListOK {
		return pending()
	}

	// A pending placeholder blocks the whole round before any classification or
	// cleanup; a failed placeholder is excluded and never touched.
	initialFormal := make([]*unstructured.Unstructured, 0, len(initial))
	for _, object := range initial {
		placeholder, failed := placeholderOfEntry(object)
		if placeholder {
			if !failed {
				return pending()
			}
			continue
		}
		if !completeInventoryObject(object) {
			return pending()
		}
		initialFormal = append(initialFormal, object)
	}
	sort.Slice(initialFormal, func(left, right int) bool {
		return initialFormal[left].GetUID() < initialFormal[right].GetUID()
	})
	for index := 1; index < len(initialFormal); index++ {
		if initialFormal[index].GetUID() == initialFormal[index-1].GetUID() {
			return pending()
		}
	}

	kept := make(map[string]string, len(initialFormal))
	for _, original := range initialFormal {
		if ctx.Err() != nil {
			return pending()
		}
		current, err := c.dynamic.Resource(entryResource).Namespace(request.Namespace).Get(ctx, original.GetName(), metav1.GetOptions{})
		if err != nil {
			if apierrors.IsForbidden(err) {
				return sourceUnavailable()
			}
			return pending()
		}
		// Any change after the initial snapshot, including a same-name
		// replacement, means this round cannot decide from that snapshot.
		if string(current.GetUID()) != string(original.GetUID()) ||
			current.GetResourceVersion() != original.GetResourceVersion() {
			return pending()
		}
		cleanup := classifyCleanup(current)
		if cleanup != "" {
			if _, err := c.reconcileLegacy(ctx, current, cleanup); err != nil {
				if apierrors.IsForbidden(err) {
					return sourceUnavailable()
				}
				return pending()
			}
		} else {
			reference, ok := ApplicationReferenceOf(current)
			if !ok {
				return pending()
			}
			application, lookup := c.inventoryApplication(ctx, reference)
			switch lookup {
			case inventoryLookupUnavailable:
				return sourceUnavailable()
			case inventoryLookupPending:
				return pending()
			case inventoryLookupGone:
				if err := c.removeEntry(ctx, current); err != nil {
					if apierrors.IsForbidden(err) {
						return sourceUnavailable()
					}
					return pending()
				}
				continue
			}
			if err := c.writeInventoryStatus(ctx, current, application, reference.Name); err != nil {
				if apierrors.IsForbidden(err) {
					return sourceUnavailable()
				}
				return pending()
			}
		}
		after, err := c.dynamic.Resource(entryResource).Namespace(request.Namespace).Get(ctx, original.GetName(), metav1.GetOptions{})
		if err != nil {
			if apierrors.IsForbidden(err) {
				return sourceUnavailable()
			}
			return pending()
		}
		if !sameEntryFacts(original, after) || !cleanupMatches(after) {
			return pending()
		}
		kept[string(after.GetUID())] = after.GetResourceVersion()
	}

	final, snapshot, state := c.listEntries(ctx, request.Namespace)
	if state == inventoryListUnreadable {
		return sourceUnavailable()
	}
	if state != inventoryListOK {
		return pending()
	}

	finalFormal := make([]*unstructured.Unstructured, 0, len(kept))
	seen := make(map[string]bool, len(kept))
	for _, object := range final {
		placeholder, failed := placeholderOfEntry(object)
		if placeholder {
			if !failed {
				return pending()
			}
			continue
		}
		if !completeInventoryObject(object) {
			return pending()
		}
		uid := string(object.GetUID())
		if seen[uid] {
			return pending()
		}
		seen[uid] = true
		finalFormal = append(finalFormal, object)
	}
	if len(finalFormal) != len(kept) {
		return pending()
	}
	for _, object := range finalFormal {
		resourceVersion, ok := kept[string(object.GetUID())]
		if !ok || resourceVersion != object.GetResourceVersion() || !cleanupMatches(object) {
			return pending()
		}
	}

	objects := make([]InventoryObject, 0, len(finalFormal))
	for _, object := range finalFormal {
		objects = append(objects, inventoryObjectOf(object))
	}
	sort.Slice(objects, func(left, right int) bool { return objects[left].UID < objects[right].UID })
	response.GateState = InventoryGatePassed
	response.SnapshotResourceVersion = &snapshot
	response.ReasonCode = nil
	response.Objects = objects
	return response
}

// inventoryApplication reads the Application a complete reference pins and
// reports whether its UID is gone, deleting, or still in place (KOSD-C-128).
func (c *Controller) inventoryApplication(ctx context.Context, reference ApplicationReference) (*unstructured.Unstructured, inventoryLookup) {
	application, err := c.dynamic.Resource(applicationResource).Namespace(reference.Namespace).Get(ctx, reference.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, inventoryLookupGone
	case apierrors.IsForbidden(err):
		return nil, inventoryLookupUnavailable
	case err != nil:
		return nil, inventoryLookupPending
	case string(application.GetUID()) != reference.UID:
		return nil, inventoryLookupGone
	case application.GetDeletionTimestamp() != nil:
		return nil, inventoryLookupGone
	default:
		return application, inventoryLookupPresent
	}
}

// writeInventoryStatus keeps the retained formal entry's cleanup classification
// cleared and its Reconciled condition in step with the in-place application.
func (c *Controller) writeInventoryStatus(ctx context.Context, entry *unstructured.Unstructured, application *unstructured.Unstructured, applicationName string) error {
	if _, err := SpecOf(entry); err != nil {
		_, writeErr := c.writeStatus(ctx, entry, "", metav1.ConditionFalse, ReasonEntryUnresolved, err.Error())
		return writeErr
	}
	if reason := UnavailableReason(application, applicationName); reason != "" {
		_, writeErr := c.writeStatus(ctx, entry, "", metav1.ConditionFalse, ReasonApplicationNotReady, reason)
		return writeErr
	}
	_, writeErr := c.writeStatus(ctx, entry, "", metav1.ConditionTrue, ReasonEntryReady, "应用 "+applicationName+" 已就绪")
	return writeErr
}

// listEntries reads one consistent full snapshot of a namespace, following
// continuation tokens to the last page and verifying every page reports the
// same list resourceVersion (KOSD-C-128).
func (c *Controller) listEntries(ctx context.Context, namespace string) ([]*unstructured.Unstructured, string, inventoryListState) {
	items := make([]*unstructured.Unstructured, 0)
	snapshot := ""
	continuation := ""
	for pages := 0; ; pages++ {
		if pages >= inventoryMaxPages {
			return nil, "", inventoryListFailed
		}
		list, err := c.dynamic.Resource(entryResource).Namespace(namespace).List(ctx, metav1.ListOptions{
			Limit:    inventoryListLimit,
			Continue: continuation,
		})
		if err != nil {
			switch {
			case apierrors.IsForbidden(err), apierrors.IsNotFound(err):
				return nil, "", inventoryListUnreadable
			default:
				return nil, "", inventoryListFailed
			}
		}
		pageVersion := list.GetResourceVersion()
		if pageVersion == "" {
			return nil, "", inventoryListFailed
		}
		if snapshot == "" {
			snapshot = pageVersion
		} else if pageVersion != snapshot {
			return nil, "", inventoryListFailed
		}
		for index := range list.Items {
			items = append(items, list.Items[index].DeepCopy())
		}
		continuation = list.GetContinue()
		if continuation == "" {
			break
		}
	}
	return items, snapshot, inventoryListOK
}

// completeInventoryObject reports whether an object has the identity a
// KOSD-C-128 response must carry.
func completeInventoryObject(object *unstructured.Unstructured) bool {
	return object.GetUID() != "" && object.GetResourceVersion() != "" && object.GetName() != ""
}

// sameEntryFacts reports whether two reads describe the same entry facts other
// than status, so a concurrent spec or metadata change cannot pass a round.
func sameEntryFacts(before, after *unstructured.Unstructured) bool {
	if before.GetUID() != after.GetUID() || before.GetGeneration() != after.GetGeneration() {
		return false
	}
	beforeSpec, _, beforeErr := unstructured.NestedMap(before.Object, "spec")
	afterSpec, _, afterErr := unstructured.NestedMap(after.Object, "spec")
	if beforeErr != nil || afterErr != nil || !reflect.DeepEqual(beforeSpec, afterSpec) {
		return false
	}
	if !reflect.DeepEqual(before.GetLabels(), after.GetLabels()) {
		return false
	}
	if !reflect.DeepEqual(before.GetAnnotations(), after.GetAnnotations()) {
		return false
	}
	return reflect.DeepEqual(before.GetDeletionTimestamp(), after.GetDeletionTimestamp())
}

// placeholderOfEntry reports whether an object is any KOSD-C-13 placeholder and
// whether it is a confirmed failed terminal placeholder: write-failure must be
// non-empty and write-success must be absent (KOSD-C-128, KOSD-C-138).
func placeholderOfEntry(object *unstructured.Unstructured) (bool, bool) {
	labels := object.GetLabels()
	annotations := object.GetAnnotations()
	placeholder := labels[PlaceholderLabel] != "" ||
		labels[plainPlaceholderLabel] != "" ||
		annotations[WriteOperationLabel] == WriteOperationRemoval
	if !placeholder {
		return false, false
	}
	failure := strings.TrimSpace(annotations[WriteFailureAnnotation]) != ""
	_, success := annotations[WriteSuccessAnnotation]
	return true, failure && !success
}

// cleanupMatches reports whether the stored cleanup classification equals the
// one the entry's own fields determine (KOSD-C-128, ADR-059).
func cleanupMatches(entry *unstructured.Unstructured) bool {
	stored, _, err := unstructured.NestedString(entry.Object, "status", "cleanupState")
	if err != nil {
		return false
	}
	return stored == classifyCleanup(entry)
}

// inventoryObjectOf renders one retained formal entry in the KOSD-C-128 wire
// shape: missing or non-string owner/cleanupState/applicationRef fields are
// null, and a non-object reference is null as a whole.
func inventoryObjectOf(entry *unstructured.Unstructured) InventoryObject {
	object := InventoryObject{
		UID:             string(entry.GetUID()),
		ResourceVersion: entry.GetResourceVersion(),
		Name:            entry.GetName(),
	}
	if owner, found, err := unstructured.NestedString(entry.Object, "spec", "owner"); err == nil && found {
		object.Owner = stringPointer(owner)
	}
	if cleanup, found, err := unstructured.NestedString(entry.Object, "status", "cleanupState"); err == nil && found && cleanup != "" {
		object.CleanupState = stringPointer(cleanup)
	}
	if raw, found, err := unstructured.NestedMap(entry.Object, "spec", "applicationRef"); err == nil && found {
		object.ApplicationRef = &InventoryRef{
			Group:           rawStringPointer(raw, "group"),
			Kind:            rawStringPointer(raw, "kind"),
			Namespace:       rawStringPointer(raw, "namespace"),
			Name:            rawStringPointer(raw, "name"),
			UID:             rawStringPointer(raw, "uid"),
			ResourceVersion: rawStringPointer(raw, "resourceVersion"),
		}
	}
	return object
}

func rawStringPointer(raw map[string]any, key string) *string {
	if value, ok := raw[key].(string); ok {
		return stringPointer(value)
	}
	return nil
}

func stringPointer(value string) *string {
	copied := value
	return &copied
}

// newInventoryRevision returns a unique non-empty revision for one round.
func newInventoryRevision() string {
	var random [8]byte
	if _, err := rand.Read(random[:]); err == nil {
		return hex.EncodeToString(random[:])
	}
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), inventoryRevisionCounter.Add(1))
}
