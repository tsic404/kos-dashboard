// Package dashtc171 verifies DASH-TC-171 from the control-plane side: every
// state the desktop shows arrives with words — the event type, reason, message,
// source and time; each server item carries its observation, so a stale item
// can keep its last value and say when it was observed; the event rules trim
// the list per account, so a section with nothing visible leaves the other
// sections readable; and a failed read is the control plane's refusal envelope,
// which names no object the caller may not see (DASH-AC-79, DASH-C-81,
// DASH-C-79, KOSD-C-64).
package dashtc171

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
	"github.com/tsic404/kos-dashboard/tests/acceptance/scaffold"
)

const (
	// guestName is the account the event rule shows the application events but
	// not the volume's.
	guestName = "guest"
	guestPass = "guest-password"
	// normalEvent and warningEvent are the two visible application events.
	normalEvent  = "app-restarted"
	warningEvent = "app-degraded"
	// hiddenEvent is about a volume the Guest may not see.
	hiddenEvent = "volume-warning"
	// hiddenSubject names the object the Guest must not learn.
	hiddenSubject = "secret-volume"
)

// pageItem is one desktop item's text and observation.
type pageItem struct {
	ID         string          `json:"id"`
	Source     string          `json:"source"`
	ObservedAt *time.Time      `json:"observedAt"`
	Stale      bool            `json:"stale"`
	Reason     string          `json:"reason"`
	Value      json.RawMessage `json:"value"`
}

// event is one notification the centre lists.
type event struct {
	Name     string    `json:"name"`
	Type     string    `json:"type"`
	Reason   string    `json:"reason"`
	Message  string    `json:"message"`
	LastSeen time.Time `json:"lastSeen"`
	Involved struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"involvedObject"`
}

// TestTC171StatusTextAndPartialRead is the case DASH-TC-171 describes.
func TestTC171StatusTextAndPartialRead(t *testing.T) {
	world := scaffold.Start(t)
	scaffold.CreateApplication(t, world.Cluster, "media", scaffold.OwnerName, nil, true)
	scaffold.CreateVolume(t, world.Cluster, hiddenSubject, scaffold.OwnerName)

	now := time.Now().UTC()
	scaffold.CreateEvent(t, world.Cluster, scaffold.Event{
		Name: normalEvent, Kind: "Application", Subject: "media",
		Type: "Normal", Reason: "Restarted", Message: "the application restarted",
		LastSeen: now.Add(-2 * time.Minute),
	})
	scaffold.CreateEvent(t, world.Cluster, scaffold.Event{
		Name: warningEvent, Kind: "Application", Subject: "media",
		Type: "Warning", Reason: "Degraded", Message: "not all replicas are ready",
		LastSeen: now.Add(-1 * time.Minute),
	})
	scaffold.CreateEvent(t, world.Cluster, scaffold.Event{
		Name: hiddenEvent, Kind: "Volume", Subject: hiddenSubject,
		Type: "Warning", Reason: "CapacityLow", Message: "the volume is nearly full",
		LastSeen: now.Add(-3 * time.Minute),
	})

	ownerFront := front.Start(t, world.Upstream)
	items := readItems(t, ownerFront)
	notifications := itemOf(t, items, "notifications")
	events := eventsOf(t, notifications)

	// The two states are distinguishable by words, not by colour: the type,
	// the reason, the message, the source and the time all travel.
	if len(events) != 3 {
		t.Fatalf("notification events = %+v, want the three the Owner may see", events)
	}
	if events[0].Type != "Warning" || events[0].Reason != "Degraded" || events[0].Message == "" {
		t.Fatalf("warning event = %+v, want its type, reason and message", events[0])
	}
	if events[1].Type != "Normal" || events[1].Reason != "Restarted" || events[1].Message == "" {
		t.Fatalf("normal event = %+v, want its type, reason and message", events[1])
	}
	if events[2].Type != "Warning" || events[2].Involved.Kind != "Volume" {
		t.Fatalf("volume event = %+v, want the Owner's volume warning", events[2])
	}
	for _, listed := range events {
		if listed.Involved.Kind == "" || listed.Involved.Name == "" || listed.LastSeen.IsZero() {
			t.Fatalf("event = %+v, want its source and time", listed)
		}
	}

	// Each server item carries its observation and freshness, which is what
	// the shell needs to keep a stale value and say when it was observed.
	for _, item := range items {
		if item.Source == "local" {
			continue
		}
		if item.ObservedAt == nil || item.ObservedAt.IsZero() {
			t.Fatalf("item %s carries no observation: %+v", item.ID, item)
		}
	}

	// The Guest sees the application events and nothing about the volume: one
	// section with no visible object leaves the rest readable (DASH-C-81).
	world.Shell.Account(t, world.Owner, guestName, guestPass, write.RoleGuest)
	guestFront := front.StartAs(t, world.Upstream, guestName, guestPass)
	guestEvents := eventsOf(t, itemOf(t, readItems(t, guestFront), "notifications"))
	if len(guestEvents) != 2 {
		t.Fatalf("guest events = %+v, want the two application events", guestEvents)
	}
	for _, listed := range guestEvents {
		if listed.Involved.Kind != "Application" {
			t.Fatalf("guest event = %+v, want only application events", listed)
		}
	}

	// A failed event read is the control plane's refusal envelope, and the
	// answer names no object the caller may not see (DASH-C-81, DASH-C-79).
	faults := scaffold.FaultyControlPlane(t, world.Upstream)
	faults.FailEventRead(true)
	failing := front.Start(t, faults.URL(t))
	refused := failing.Call(http.MethodGet, "/api/v1/desktop", nil)
	if refused.Status != http.StatusServiceUnavailable {
		t.Fatalf("desktop read with a failing event source = %d %v, want 503", refused.Status, refused.Body)
	}
	if code := front.ErrorCode(refused); code != "unavailable" {
		t.Fatalf("refusal code = %q, want the control plane's unavailable", code)
	}
	for _, forbidden := range []string{hiddenSubject, hiddenEvent, normalEvent, warningEvent} {
		if strings.Contains(refused.Body, forbidden) {
			t.Fatalf("refusal names %q, want no event or object: %s", forbidden, refused.Body)
		}
	}
}

// readItems reads the desktop page and answers its items.
func readItems(t *testing.T, desktop *front.Front) []pageItem {
	t.Helper()
	answer := desktop.Call(http.MethodGet, "/api/v1/desktop", nil)
	if answer.Status != http.StatusOK {
		t.Fatalf("read the desktop page = %d %v", answer.Status, answer.Body)
	}
	var page struct {
		Items []pageItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(answer.Body), &page); err != nil {
		t.Fatalf("decode the desktop page: %v", err)
	}
	return page.Items
}

// itemOf resolves one desktop item.
func itemOf(t *testing.T, items []pageItem, id string) pageItem {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("desktop items = %+v, want %q", items, id)
	return pageItem{}
}

// eventsOf decodes the notification centre's events.
func eventsOf(t *testing.T, item pageItem) []event {
	t.Helper()
	var centre struct {
		Events json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal(item.Value, &centre); err != nil {
		t.Fatalf("decode the notification centre: %v", err)
	}
	var events []event
	if err := json.Unmarshal(centre.Events, &events); err != nil {
		t.Fatalf("decode the centre's events: %v", err)
	}
	return events
}
