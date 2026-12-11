package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/tsic404/kosd/api/v1beta1"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// The answers the shortcut routes distinguish before they reach the browser
// (DASH-C-82, DASH-C-84).
var (
	// ErrNoAccount reports a request whose session account could not be
	// resolved; no entry may be read or written without one.
	ErrNoAccount = errors.New("desktop: the request carries no account")
	// ErrInvalidInstance reports a request that names no complete instance.
	ErrInvalidInstance = errors.New("desktop: the request names no instance")
	// ErrInstanceInvisible reports an instance the session cannot see. The
	// route answers it without disclosing whether the instance exists.
	ErrInstanceInvisible = errors.New("desktop: the instance is not visible to this session")
	// ErrShortcutUnknown reports an entry that does not exist.
	ErrShortcutUnknown = errors.New("desktop: the shortcut does not exist")
)

// Instance names one installed program instance by its Application object. The
// reference stays the application's own identity, so renaming a downstream
// object or an endpoint keeps the entry on the same instance (DASH-C-30,
// DASH-C-82).
type Instance struct {
	// Namespace is the application's namespace.
	Namespace string
	// Application is the Application object's name in that namespace.
	Application string
}

// Ref renders the stable instance reference: namespace and application name.
func (i Instance) Ref() string { return i.Namespace + "/" + i.Application }

// Shortcut is one desktop entry the caller owns (DASH-C-84): its identity, the
// instance it pins and the label the desktop shows for it.
type Shortcut struct {
	// ID is the entry object's name.
	ID string `json:"id"`
	// InstanceRef is the stable reference of the instance the entry pins.
	InstanceRef string `json:"instanceRef"`
	// DisplayName is the label the desktop shows.
	DisplayName string `json:"displayName"`
}

// ShortcutRead is the caller's own entries for one instance. An empty Items is
// the answer for "no own entry"; a failed read is never reported this way.
type ShortcutRead struct {
	// ObservedAt is the oldest observation the answer is built from
	// (KOSD-C-13).
	ObservedAt time.Time `json:"observedAt"`
	// Stale marks an answer older than StaleThreshold.
	Stale bool `json:"stale"`
	// Items are the caller's own entries for the instance.
	Items []Shortcut `json:"items"`
}

// instanceRead is one visibility judgement and the projection it was read from.
type instanceRead struct {
	visible bool
	source  []projection
}

// Own reads the caller's own entries for one instance (DASH-C-84). An instance
// the session cannot see discloses no entry; a source that cannot be read is a
// failure, not an empty collection.
func (c *Client) Own(ctx context.Context, instance Instance) (ShortcutRead, error) {
	if c.account == "" {
		return ShortcutRead{}, ErrNoAccount
	}
	if instance.Namespace == "" || instance.Application == "" {
		return ShortcutRead{}, ErrInvalidInstance
	}
	instanceRead, failure := c.instanceRead(ctx, instance)
	if failure != nil {
		return ShortcutRead{}, failure
	}
	if !instanceRead.visible {
		return ShortcutRead{ObservedAt: c.now().UTC(), Items: []Shortcut{}}, nil
	}
	entries, failure := c.listIn(ctx, dock.EntryKind, dock.APIGroup+"/"+dock.EntryVersion, instance.Namespace)
	if failure != nil {
		return ShortcutRead{}, failure
	}
	items := make([]Shortcut, 0, len(entries))
	for _, item := range entries {
		spec, err := dock.SpecOf(objectOf(item.Object))
		if err != nil || spec.Owner != c.account || spec.Application != instance.Application {
			continue
		}
		items = append(items, Shortcut{ID: item.Ref.Name, InstanceRef: instance.Ref(), DisplayName: spec.DisplayName})
	}
	sort.Slice(items, func(left, right int) bool { return items[left].ID < items[right].ID })
	observedAt, stale := observe(c.now(), entries, instanceRead.source)
	read := ShortcutRead{Stale: stale, Items: items}
	if observedAt != nil {
		read.ObservedAt = observedAt.UTC()
	} else {
		read.ObservedAt = c.now().UTC()
	}
	return read, nil
}

// Visible reports whether the session can see one instance. Pinning is limited
// to a visible instance, so the write judgement asks before anything is
// submitted (DASH-C-82).
func (c *Client) Visible(ctx context.Context, instance Instance) (bool, error) {
	if c.account == "" {
		return false, ErrNoAccount
	}
	if instance.Namespace == "" || instance.Application == "" {
		return false, ErrInvalidInstance
	}
	read, failure := c.instanceRead(ctx, instance)
	if failure != nil {
		return false, failure
	}
	return read.visible, nil
}

// ShortcutEntry is one stored shortcut as a write judges it: the account it belongs to
// and the version a change or removal must match (DASH-C-82, KOSD-C-12). An
// entry that is gone answers ErrShortcutUnknown; an unreadable entry source
// keeps its failure.
type ShortcutEntry struct {
	// Owner is the local account the entry belongs to.
	Owner string
	// Version is the stored resource version the caller confirmed.
	Version string
}

// EntryOf reads one entry for a write. The version it returns is the one the
// control plane requires the write to carry, so a concurrent change is a
// conflict rather than a silent overwrite (KOSD-C-12).
func (c *Client) EntryOf(ctx context.Context, namespace, name string) (ShortcutEntry, error) {
	if namespace == "" || name == "" {
		return ShortcutEntry{}, ErrInvalidInstance
	}
	object, failure := c.shortcutOf(ctx, namespace, name)
	if failure != nil {
		if failure.Status == http.StatusNotFound {
			return ShortcutEntry{}, ErrShortcutUnknown
		}
		return ShortcutEntry{}, failure
	}
	spec, err := dock.SpecOf(object)
	if err != nil {
		return ShortcutEntry{}, ErrShortcutUnknown
	}
	return ShortcutEntry{Owner: spec.Owner, Version: object.GetResourceVersion()}, nil
}

// instanceRead reports whether the session can see one instance. The
// application projection already applies the session's visibility (KOSD-C-59),
// so an instance missing from it is invisible or does not exist.
func (c *Client) instanceRead(ctx context.Context, instance Instance) (instanceRead, *Failure) {
	applications, failure := c.listIn(ctx, "Application", v1beta1.GroupVersion.String(), instance.Namespace)
	if failure != nil {
		return instanceRead{}, failure
	}
	read := instanceRead{source: applications}
	for _, item := range applications {
		if item.Ref.Namespace == instance.Namespace && item.Ref.Name == instance.Application {
			read.visible = true
			break
		}
	}
	return read, nil
}

// shortcutOf reads one entry object.
func (c *Client) shortcutOf(ctx context.Context, namespace, name string) (*unstructured.Unstructured, *Failure) {
	query := url.Values{}
	query.Set("apiVersion", dock.APIGroup+"/"+dock.EntryVersion)
	query.Set("namespace", namespace)
	payload, failure := c.get(ctx, "/api/v1/resources/"+dock.EntryKind+"/"+name, query)
	if failure != nil {
		return nil, failure
	}
	var read projection
	if err := json.Unmarshal(payload, &read); err != nil {
		return nil, &Failure{Status: http.StatusBadGateway}
	}
	return objectOf(read.Object), nil
}

// ownEntries keeps the entries the signed-in account owns. An entry that names
// no owner belongs to nobody, and one whose spec cannot be read cannot prove
// ownership, so neither is shown (DASH-C-84).
func (c *Client) ownEntries(entries []projection) []projection {
	owned := make([]projection, 0, len(entries))
	for _, item := range entries {
		spec, err := dock.SpecOf(objectOf(item.Object))
		if err != nil || spec.Owner == "" || spec.Owner != c.account {
			continue
		}
		owned = append(owned, item)
	}
	return owned
}
