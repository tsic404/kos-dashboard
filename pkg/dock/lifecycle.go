package dock

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/api/v1beta1"
	"github.com/tsic404/kosd/pkg/reconcile"
	"github.com/tsic404/kosd/pkg/state"
	"github.com/tsic404/kosd/pkg/write"
)

// The controller identity and the declarative reference it observes (C-19,
// C-20).
const (
	// EntryControllerID names the desktop entry controller contribution.
	EntryControllerID = "desktop-entry"
	// ApplicationKind is the kernel class an entry points at.
	ApplicationKind = "Application"
	// ApplicationRefPath is the entry spec field that carries the declarative
	// reference to the application the entry opens (C-19). The fixed user
	// write path records it when the entry is pinned (DASH-C-30); the
	// controller reads it and never writes spec.
	ApplicationRefPath = "spec.applicationRef"
)

// Cleanup classifications the controller records in status.cleanupState for
// stored entries that ADR-059 does not let it verify automatically.
const (
	// CleanupStateLegacyOwnerUnavailable marks an entry whose spec.owner is
	// missing or not a non-empty, non-whitespace string.
	CleanupStateLegacyOwnerUnavailable = "legacy_owner_unavailable"
	// CleanupStateLegacyUnverifiable marks an owned entry whose application
	// reference is incomplete, names another group or class, or points outside
	// the entry's namespace.
	CleanupStateLegacyUnverifiable = "legacy_unverifiable"
)

// The Reconciled reasons this controller writes (C-07).
const (
	// ReasonEntryReady marks an entry whose application opens.
	ReasonEntryReady = "ApplicationReady"
	// ReasonApplicationNotReady marks an entry kept because its application is
	// installed but not usable; the entry is never deleted for that (C-30).
	ReasonApplicationNotReady = "ApplicationNotReady"
	// ReasonEntryUnresolved marks an entry the controller cannot resolve.
	ReasonEntryUnresolved = "EntryUnresolved"
)

// maxDeleteAttempts bounds the conflict re-read loop of one round: each
// conflict re-reads the entry and re-verifies the target facts instead of
// reusing a stale decision (KOSD-C-107).
const maxDeleteAttempts = 3

// entryResource is this package's own object class.
var entryResource = schema.GroupVersionResource{
	Group: APIGroup, Version: EntryVersion, Resource: EntryResource,
}

// applicationResource is the kernel class the reference names (C-19).
var applicationResource = schema.GroupVersionResource{
	Group: api.Group, Version: v1beta1.Version, Resource: "applications",
}

// Config wires the entry controller to the cluster it serves.
type Config struct {
	// Dynamic reads this package's objects and the applications they open.
	Dynamic dynamic.Interface
	// Writer writes as the extension controller (C-20); its scope carries this
	// package's API group and nothing else.
	Writer *write.Writer
}

// Controller is the desktop entry lifecycle controller (C-20). It keeps the
// entries of installed applications, removes the entries of a verified
// application instance that is going away, and maintains each entry's
// Reconciled condition and cleanup classification through status alone.
// It never writes spec: the fixed user write path records spec.applicationRef
// and the entry's owner when it pins the entry (DASH-C-30, ADR-059).
//
// The host registers it with the declared write scope, delivers requests for
// the kernel classes its ReadScope names, and calls Sync before serving the
// class again (C-19, C-28).
type Controller struct {
	dynamic dynamic.Interface
	writer  *write.Writer
}

// NewController builds the entry controller.
func NewController(config Config) *Controller {
	return &Controller{dynamic: config.Dynamic, writer: config.Writer}
}

// Reconcile runs one round. An entry request reconciles that entry; an
// application request reconciles every entry that names the application, so an
// uninstall reaches its entries as soon as it starts.
func (c *Controller) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	switch request.Kind {
	case EntryKind:
		return c.reconcileEntry(ctx, request)
	case ApplicationKind:
		return c.reconcileApplication(ctx, request)
	default:
		return reconcile.Result{}, nil
	}
}

// Sync reconciles every stored entry once. A component that becomes active runs
// it before it serves the entry class again, so the entries of applications
// uninstalled while it was not serving are removed first (C-28, C-30).
func (c *Controller) Sync(ctx context.Context) error {
	list, err := c.dynamic.Resource(entryResource).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("list desktop entries: %w", err)
	}
	requests := make([]reconcile.Request, 0, len(list.Items))
	for index := range list.Items {
		object := &list.Items[index]
		if placeholder, _ := placeholderOfEntry(object); placeholder {
			continue
		}
		requests = append(requests, reconcile.Request{Kind: EntryKind, Namespace: object.GetNamespace(), Name: object.GetName()})
	}
	sort.Slice(requests, func(left, right int) bool {
		return requests[left].Namespace+"/"+requests[left].Name < requests[right].Namespace+"/"+requests[right].Name
	})
	for _, request := range requests {
		if _, err := c.Reconcile(ctx, request); err != nil {
			return err
		}
	}
	return nil
}

// reconcileEntry keeps or removes one entry from the authoritative state of the
// application instance its reference names. A conflict on delete re-reads the
// entry and re-verifies the target before deciding again (KOSD-C-107).
func (c *Controller) reconcileEntry(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	for attempt := 0; ; attempt++ {
		entry, err := c.dynamic.Resource(entryResource).Namespace(request.Namespace).Get(ctx, request.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return reconcile.Result{}, nil
		}
		if err != nil {
			return reconcile.Result{}, fmt.Errorf("read desktop entry %s/%s: %w", request.Namespace, request.Name, err)
		}
		// Placeholders belong to the user-write and legacy-removal machinery;
		// the lifecycle controller must neither classify nor delete them
		// (KOSD-C-128, KOSD-C-138).
		if placeholder, _ := placeholderOfEntry(entry); placeholder {
			return reconcile.Result{}, nil
		}
		cleanup := classifyCleanup(entry)
		if cleanup != "" {
			return c.reconcileLegacy(ctx, entry, cleanup)
		}
		reference, ok := ApplicationReferenceOf(entry)
		if !ok {
			return c.reconcileLegacy(ctx, entry, CleanupStateLegacyUnverifiable)
		}
		application, err := c.dynamic.Resource(applicationResource).Namespace(reference.Namespace).Get(ctx, reference.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			// The referenced UID no longer exists; a same-name replacement is
			// not the application this entry pinned.
			if err := c.removeEntry(ctx, entry); err != nil {
				if apierrors.IsConflict(err) && attempt+1 < maxDeleteAttempts {
					continue
				}
				return reconcile.Result{}, fmt.Errorf("remove desktop entry %s/%s: %w", entry.GetNamespace(), entry.GetName(), err)
			}
			return reconcile.Result{}, nil
		case err != nil:
			return reconcile.Result{}, fmt.Errorf("read application %s/%s: %w", reference.Namespace, reference.Name, err)
		case string(application.GetUID()) != reference.UID:
			// A new object now carries the name: the old UID is gone, and the
			// entry is removed with it instead of being rebound.
			if err := c.removeEntry(ctx, entry); err != nil {
				if apierrors.IsConflict(err) && attempt+1 < maxDeleteAttempts {
					continue
				}
				return reconcile.Result{}, fmt.Errorf("remove desktop entry %s/%s: %w", entry.GetNamespace(), entry.GetName(), err)
			}
			return reconcile.Result{}, nil
		case application.GetDeletionTimestamp() != nil:
			// The referenced application entered deletion: removing the entry
			// releases the uninstall its reference holds (C-19, DASH-C-30).
			if err := c.removeEntry(ctx, entry); err != nil {
				if apierrors.IsConflict(err) && attempt+1 < maxDeleteAttempts {
					continue
				}
				return reconcile.Result{}, fmt.Errorf("remove desktop entry %s/%s: %w", entry.GetNamespace(), entry.GetName(), err)
			}
			return reconcile.Result{}, nil
		}
		// The referenced UID is in place and not deleting: the entry stays
		// regardless of the application's phase or reachability.
		if _, specErr := SpecOf(entry); specErr != nil {
			return c.writeStatus(ctx, entry, "", metav1.ConditionFalse, ReasonEntryUnresolved, specErr.Error())
		}
		if reason := UnavailableReason(application, reference.Name); reason != "" {
			return c.writeStatus(ctx, entry, "", metav1.ConditionFalse, ReasonApplicationNotReady, reason)
		}
		return c.writeStatus(ctx, entry, "", metav1.ConditionTrue, ReasonEntryReady, "应用 "+reference.Name+" 已就绪")
	}
}

// reconcileLegacy keeps a stored entry whose owner or reference ADR-059 does
// not let the controller verify. The static classification is persisted even
// when the application state is unavailable; the entry is never deleted or
// rebound.
func (c *Controller) reconcileLegacy(ctx context.Context, entry *unstructured.Unstructured, cleanup string) (reconcile.Result, error) {
	spec, err := SpecOf(entry)
	if err != nil {
		return c.writeStatus(ctx, entry, cleanup, metav1.ConditionFalse, ReasonEntryUnresolved, err.Error())
	}
	applicationName := spec.Application
	if applicationName == "" {
		if reference, ok := ApplicationReferenceOf(entry); ok {
			applicationName = reference.Name
		}
	}
	if applicationName == "" {
		return c.writeStatus(ctx, entry, cleanup, metav1.ConditionFalse, ReasonEntryUnresolved, "条目未声明所属应用")
	}
	application, err := c.dynamic.Resource(applicationResource).Namespace(entry.GetNamespace()).Get(ctx, applicationName, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		if _, writeErr := c.writeStatus(ctx, entry, cleanup, metav1.ConditionFalse, ReasonEntryUnresolved, "读取应用失败："+err.Error()); writeErr != nil {
			return reconcile.Result{}, writeErr
		}
		return reconcile.Result{}, fmt.Errorf("read application %s/%s: %w", entry.GetNamespace(), applicationName, err)
	}
	if apierrors.IsNotFound(err) {
		application = nil
	}
	if reason := UnavailableReason(application, applicationName); reason != "" {
		return c.writeStatus(ctx, entry, cleanup, metav1.ConditionFalse, ReasonApplicationNotReady, reason)
	}
	return c.writeStatus(ctx, entry, cleanup, metav1.ConditionTrue, ReasonEntryReady, "应用 "+applicationName+" 已就绪")
}

// classifyCleanup derives the static cleanup classification from the stored
// entry fields alone (ADR-059). The order is fixed: an unusable owner hides a
// reference problem, and anything else is not a legacy entry.
func classifyCleanup(entry *unstructured.Unstructured) string {
	owner, found, err := unstructured.NestedString(entry.Object, "spec", "owner")
	if err != nil || !found || strings.TrimSpace(owner) == "" {
		return CleanupStateLegacyOwnerUnavailable
	}
	if _, ok := ApplicationReferenceOf(entry); !ok {
		return CleanupStateLegacyUnverifiable
	}
	return ""
}

// reconcileApplication reconciles every entry that names one application, so a
// round of the application's own controller reaches its entries.
func (c *Controller) reconcileApplication(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	list, err := c.dynamic.Resource(entryResource).Namespace(request.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, fmt.Errorf("list desktop entries: %w", err)
	}
	for index := range list.Items {
		object := &list.Items[index]
		if placeholder, _ := placeholderOfEntry(object); placeholder {
			continue
		}
		if !entryNamesApplication(object, request.Name) {
			continue
		}
		round := reconcile.Request{Kind: EntryKind, Namespace: object.GetNamespace(), Name: object.GetName()}
		if _, err := c.reconcileEntry(ctx, round); err != nil {
			return reconcile.Result{}, err
		}
	}
	return reconcile.Result{}, nil
}

// entryNamesApplication reports whether a stored entry belongs to one
// application: a complete reference is matched by its referenced name alone,
// while a legacy entry falls back to the display field.
func entryNamesApplication(entry *unstructured.Unstructured, name string) bool {
	if reference, ok := ApplicationReferenceOf(entry); ok {
		return reference.Name == name
	}
	spec, err := SpecOf(entry)
	return err == nil && spec.Application == name
}

// writeStatus stores the entry's Reconciled condition and cleanup
// classification through the status subresource alone (DASH-C-30, ADR-059).
// An entry that already stores the observed status takes the short-circuit, so
// a repeated round does not move its resource version (C-06).
func (c *Controller) writeStatus(ctx context.Context, entry *unstructured.Unstructured, cleanup string, status metav1.ConditionStatus, reason, message string) (reconcile.Result, error) {
	generation := entry.GetGeneration()
	observed := entryStatus{}
	if raw, found, err := unstructured.NestedMap(entry.Object, "status"); err != nil {
		return reconcile.Result{}, fmt.Errorf("read the status of %s: %w", entry.GetName(), err)
	} else if found {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &observed); err != nil {
			return reconcile.Result{}, fmt.Errorf("decode the status of %s: %w", entry.GetName(), err)
		}
	}
	condition := state.Condition(api.ConditionReconciled, status, generation, reason, message)
	conditions := state.Set(append([]metav1.Condition(nil), observed.Conditions...), condition)
	if reflect.DeepEqual(conditions, observed.Conditions) && observed.ObservedGeneration == generation &&
		observed.CleanupState == cleanup {
		return reconcile.Result{}, nil
	}
	observed.ObservedGeneration = generation
	observed.Conditions = conditions
	observed.CleanupState = cleanup
	encoded, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&observed)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("encode the status of %s: %w", entry.GetName(), err)
	}
	document := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": APIGroup + "/" + EntryVersion,
		"kind":       EntryKind,
		"metadata":   map[string]any{"name": entry.GetName(), "namespace": entry.GetNamespace()},
		"status":     encoded,
	}}
	if _, err := c.writer.Apply(ctx, write.SubjectExtensionReconciler, write.Session{}, write.PartStatus, document); err != nil {
		return reconcile.Result{}, fmt.Errorf("write desktop entry status %s: %w", entry.GetName(), err)
	}
	return reconcile.Result{}, nil
}

// removeEntry deletes one entry as the extension controller with the entry's
// own UID and resourceVersion as preconditions, then reads the entry back. An
// accepted delete that has not left storage is a failure, not a success
// (KOSD-C-107, DASH-C-30).
func (c *Controller) removeEntry(ctx context.Context, entry *unstructured.Unstructured) error {
	ref := write.RefOf(entry)
	uid := entry.GetUID()
	version := entry.GetResourceVersion()
	if uid == "" || version == "" {
		return fmt.Errorf("desktop entry %s/%s carries no UID or resourceVersion for a conditional delete", entry.GetNamespace(), entry.GetName())
	}
	request := write.Request{
		Subject: write.SubjectExtensionReconciler,
		Object:  ref,
		Verb:    write.VerbDelete,
		Parts:   []write.Part{write.PartObject},
		Current: entry,
		Scope:   c.writer.Scope,
	}
	if err := write.Admit(request); err != nil {
		return err
	}
	plural, err := c.writer.ResourceName(ref)
	if err != nil {
		return err
	}
	resource := c.writer.Dynamic.Resource(schema.GroupVersionResource{
		Group: ref.Group, Version: ref.Version, Resource: plural,
	}).Namespace(ref.Namespace)
	if err := resource.Delete(ctx, ref.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version},
	}); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if _, err := resource.Get(ctx, ref.Name, metav1.GetOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("confirm removal: %w", err)
	}
	return fmt.Errorf("desktop entry %s/%s is still stored after the delete request", entry.GetNamespace(), entry.GetName())
}

// entryStatus is the status shape the controller keeps for one entry.
type entryStatus struct {
	ObservedGeneration int64              `json:"observedGeneration,omitempty"`
	Conditions         []metav1.Condition `json:"conditions,omitempty"`
	CleanupState       string             `json:"cleanupState,omitempty"`
}
