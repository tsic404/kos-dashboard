// Package dashtc169 verifies DASH-TC-169: the notification centre lists the
// recent events the account may see, in time order, with each event's source
// and time; an event outside the read window or about an object the account may
// not see is absent; another product's external delivery record never enters
// the panel; a successful empty read is a page with an empty event list while a
// failed read is the control plane's refusal; and the event stream reports the
// failure as stale instead of claiming there are no events (DASH-AC-77,
// DASH-C-79, KOSD-C-64, KOSD-C-13, NOTIFY-C-3, NOTIFY-C-7).
package dashtc169

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/bff"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/tsic404/kosd/pkg/write"
	"github.com/tsic404/kosd/tests/integration/harness"

	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
	"github.com/tsic404/kos-dashboard/tests/acceptance/scaffold"
)

const (
	// guestName is the account the event rule shows no event at all.
	guestName    = "guest"
	guestPass    = "guest-password"
	memberEvent  = "app-restarted"
	ownEvent     = "volume-warning"
	oldEvent     = "volume-old"
	deliveryName = "delivery-1"
	deliveryOf   = "player-started"
	window       = "1h0m0s"
)

// event is one notification the centre lists.
type event struct {
	Name           string    `json:"name"`
	Namespace      string    `json:"namespace"`
	Type           string    `json:"type"`
	Reason         string    `json:"reason"`
	Message        string    `json:"message"`
	Count          int64     `json:"count"`
	LastSeen       time.Time `json:"lastSeen"`
	InvolvedObject struct {
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	} `json:"involvedObject"`
}

// centre is the notification centre's value.
type centre struct {
	ObservedAt time.Time       `json:"observedAt"`
	Window     string          `json:"window"`
	Events     json.RawMessage `json:"events"`
	Unread     *int            `json:"unread"`
}

// panel reads the desktop page and answers its notification centre.
func panel(t *testing.T, desktop *front.Front) (centre, []event, string) {
	t.Helper()
	answer := desktop.Call(http.MethodGet, "/api/v1/desktop", nil)
	if answer.Status != http.StatusOK {
		t.Fatalf("read the desktop page = %d %v", answer.Status, answer.Body)
	}
	var page struct {
		Items []struct {
			ID    string          `json:"id"`
			Value json.RawMessage `json:"value"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(answer.Body), &page); err != nil {
		t.Fatalf("decode the desktop page: %v", err)
	}
	for _, item := range page.Items {
		if item.ID != "notifications" {
			continue
		}
		var read centre
		if err := json.Unmarshal(item.Value, &read); err != nil {
			t.Fatalf("decode the notification centre: %v", err)
		}
		var events []event
		if err := json.Unmarshal(read.Events, &events); err != nil {
			t.Fatalf("decode the centre's events: %v", err)
		}
		return read, events, string(item.Value)
	}
	t.Fatalf("desktop page carries no notification centre: %s", answer.Body)
	return centre{}, nil, ""
}

// names renders the events of one read in order.
func names(events []event) string {
	listed := make([]string, 0, len(events))
	for _, item := range events {
		listed = append(listed, item.Name)
	}
	return strings.Join(listed, ",")
}

// TestTC169EventSourceAndEmptyResult is the case DASH-TC-169 describes.
func TestTC169EventSourceAndEmptyResult(t *testing.T) {
	world := scaffold.Start(t)
	scaffold.DeliveryClass(t, world)
	scaffold.CreateApplication(t, world.Cluster, "media", scaffold.OwnerName, nil, false)
	scaffold.CreateVolume(t, world.Cluster, "data", scaffold.OwnerName)

	now := time.Now().UTC()
	// The two recent events are visible to the Owner; the old event is outside
	// the one-hour window; the delivery record belongs to the notification
	// product and is not an event.
	scaffold.CreateEvent(t, world.Cluster, scaffold.Event{
		Name: memberEvent, Kind: "Application", Subject: "media",
		Type: "Normal", Reason: "Restarted", Message: "the application restarted",
		LastSeen: now.Add(-1 * time.Minute),
	})
	scaffold.CreateEvent(t, world.Cluster, scaffold.Event{
		Name: ownEvent, Kind: "Volume", Subject: "data",
		Type: "Warning", Reason: "CapacityLow", Message: "the volume is nearly full",
		LastSeen: now.Add(-5 * time.Minute),
	})
	scaffold.CreateEvent(t, world.Cluster, scaffold.Event{
		Name: oldEvent, Kind: "Volume", Subject: "data",
		Type: "Warning", Reason: "Old", Message: "outside the read window",
		LastSeen: now.Add(-2 * time.Hour),
	})
	scaffold.CreateDeliveryRecord(t, world.Cluster, deliveryName, deliveryOf)

	guest := world.Shell.Account(t, world.Owner, guestName, guestPass, write.RoleGuest)
	ownerFront := front.Start(t, world.Upstream)
	guestFront := front.StartAs(t, world.Upstream, guestName, guestPass)

	// The Owner sees both visible events, newest first, each with its source
	// and its time; the old event and the delivery record are absent.
	read, events, raw := panel(t, ownerFront)
	if got := names(events); got != memberEvent+","+ownEvent {
		t.Fatalf("owner events = %q, want the two visible events newest first", got)
	}
	if read.Window != window {
		t.Fatalf("owner window = %q, want %q", read.Window, window)
	}
	if read.ObservedAt.IsZero() {
		t.Fatal("owner centre carries no observation")
	}
	if events[0].InvolvedObject.Kind != "Application" || events[0].InvolvedObject.Name != "media" ||
		events[0].Namespace != "default" || events[0].LastSeen.IsZero() ||
		events[0].Type != "Normal" || events[0].Reason != "Restarted" || events[0].Message == "" {
		t.Fatalf("application event = %+v, want its subject, source and time", events[0])
	}
	if events[1].InvolvedObject.Kind != "Volume" || events[1].InvolvedObject.Name != "data" ||
		events[1].Type != "Warning" || events[1].Reason != "CapacityLow" {
		t.Fatalf("volume event = %+v, want its subject and warning state", events[1])
	}
	for _, forbidden := range []string{oldEvent, deliveryName, deliveryOf, "deliveryRecord", "channel", "email"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("notification centre carries %q, want no outside event or delivery record: %s", forbidden, raw)
		}
	}

	// The event route answers the same list: the panel is a read of that route,
	// not a second source (KOSD-C-12, KOSD-C-64).
	status, direct := world.Shell.Call(t, http.MethodGet, "/api/v1/events?limit=100", nil, world.Owner)
	if status != http.StatusOK {
		t.Fatalf("read the events directly = %d %v", status, direct)
	}
	if got := directNames(t, direct); got != names(events) {
		t.Fatalf("direct events = %q, want the panel's %q", got, names(events))
	}

	// The Guest is shown the application's event but not the volume's: the
	// panel lists only the sources that account may read out of one event read
	// (KOSD-C-64).
	_, guestMixed, _ := panel(t, guestFront)
	if got := names(guestMixed); got != memberEvent {
		t.Fatalf("guest events while both events exist = %q, want only the application event", got)
	}

	// Removing the one event the Guest may see leaves an account with no
	// visible event: the successful empty read is an empty list with its
	// observation, not an omission, and the direct route agrees (KOSD-C-64).
	deleteEvent(t, world.Cluster, memberEvent)
	guestStatus, guestDirect := world.Shell.Call(t, http.MethodGet, "/api/v1/events?limit=100", nil,
		guest)
	if guestStatus != http.StatusOK || directNames(t, guestDirect) != "" {
		t.Fatalf("guest direct events = %d %v, want an empty readable list", guestStatus, guestDirect)
	}
	empty, guestEvents, guestRaw := panel(t, guestFront)
	if len(guestEvents) != 0 || string(empty.Events) == "null" {
		t.Fatalf("guest events = %s, want an empty readable list", guestRaw)
	}
	if empty.Window != window || empty.ObservedAt.IsZero() {
		t.Fatalf("guest centre = %+v, want an observed empty read", empty)
	}

	// The failed read is the control plane's refusal, not an empty panel: the
	// two answers stay distinguishable (DASH-C-79).
	faults := scaffold.FaultyControlPlane(t, world.Upstream)
	faults.FailEventRead(true)
	failedFront, failedCookies := startStream(t, faults.URL(t), scaffold.OwnerName, scaffold.OwnerPassword)
	failed := call(t, failedFront, http.MethodGet, "/api/v1/desktop", nil, failedCookies)
	if failed.status != http.StatusServiceUnavailable {
		t.Fatalf("desktop page while the event read fails = %d %v, want %d",
			failed.status, failed.body, http.StatusServiceUnavailable)
	}
	if code := failureCode(failed.body); code != "unavailable" {
		t.Fatalf("failed desktop page code = %q, want the control plane's %q", code, "unavailable")
	}
	if strings.Contains(failed.body, `"notifications"`) {
		t.Fatalf("failed desktop page carries a notification centre: %s", failed.body)
	}

	// The stream distinguishes the same two states: an empty read is one
	// `events` frame with an empty list, a failed read is a `stale` frame with
	// its reason. Neither claims events the read did not observe (KOSD-C-64).
	stream, guestCookies := startStream(t, world.Upstream, guestName, guestPass)
	response, reader := openStream(t, stream, guestCookies)
	defer response.Body.Close()
	if first := nextEvent(t, reader); first.name != "events" || len(eventsOf(t, first)) != 0 {
		t.Fatalf("empty stream frame = %+v, want one events frame with an empty list", first)
	}

	// A failure before any observation says why it is empty and carries no
	// observation (KOSD-C-64).
	faults.FailEventRead(true)
	brokenStream, brokenCookies := startStream(t, faults.URL(t), scaffold.OwnerName, scaffold.OwnerPassword)
	brokenResponse, brokenReader := openStream(t, brokenStream, brokenCookies)
	defer brokenResponse.Body.Close()
	broken := nextEvent(t, brokenReader)
	if broken.name != "stale" || broken.data["observedAt"] != nil || broken.data["stale"] != true {
		t.Fatalf("stream before any observation = %+v, want a stale frame with no observation", broken)
	}
	if reason, _ := broken.data["reason"].(string); !strings.Contains(reason, "控制面事件读取失败") {
		t.Fatalf("stale frame reason = %q, want the read failure", reason)
	}

	// After one observed read, the failure keeps that observation and marks it
	// stale; it does not send an empty event list (KOSD-C-64).
	scaffold.CreateEvent(t, world.Cluster, scaffold.Event{
		Name: "app-retried", Kind: "Application", Subject: "media",
		Type: "Normal", Reason: "Retried", Message: "the application started again",
		LastSeen: time.Now().UTC().Add(-10 * time.Second),
	})
	faults.FailEventRead(false)
	liveStream, liveCookies := startStream(t, faults.URL(t), scaffold.OwnerName, scaffold.OwnerPassword)
	liveResponse, liveReader := openStream(t, liveStream, liveCookies)
	defer liveResponse.Body.Close()
	observed := nextEvent(t, liveReader)
	if observed.name != "events" || len(eventsOf(t, observed)) != 2 {
		t.Fatalf("first live frame = %+v, want the two visible events", observed)
	}
	firstAt := observedTime(t, observed.data["observedAt"])
	faults.FailEventRead(true)
	stale := nextEvent(t, liveReader)
	if stale.name != "stale" {
		t.Fatalf("frame after the read failed = %+v, want stale", stale)
	}
	staleAt := observedTime(t, stale.data["observedAt"])
	if !staleAt.Equal(firstAt) {
		t.Fatalf("stale frame observation = %v, want the last read's %v", staleAt, firstAt)
	}
	if reason, _ := stale.data["reason"].(string); !strings.Contains(reason, "控制面事件读取失败") {
		t.Fatalf("stale frame reason = %q, want the read failure", reason)
	}
}

// response is one answer this case's fronts gave.
type response struct {
	status int
	body   string
}

// call sends one request to one front and decodes the answer.
func call(t *testing.T, server *httptest.Server, method, path string, body io.Reader, cookies http.Header) response {
	t.Helper()
	answer, payload := do(t, server, method, path, body, cookies)
	return response{status: answer.StatusCode, body: payload}
}

// do sends one request and answers its body.
func do(t *testing.T, server *httptest.Server, method, path string, body io.Reader, cookies http.Header) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(method, server.URL+path, body)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	if cookies != nil {
		request.Header.Set("Cookie", cookies.Get("Cookie"))
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	answer, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer answer.Body.Close()
	payload, _ := io.ReadAll(answer.Body)
	return answer, string(payload)
}

// failureCode reads the error code of one refusal body.
func failureCode(body string) string {
	decoded := map[string]any{}
	_ = json.Unmarshal([]byte(body), &decoded)
	failure, _ := decoded["error"].(map[string]any)
	code, _ := failure["code"].(string)
	return code
}

// observedTime reads one frame's observation.
func observedTime(t *testing.T, value any) time.Time {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("observation = %v, want a timestamp", value)
	}
	moment, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatalf("parse observation %q: %v", text, err)
	}
	return moment
}

// deleteEvent removes one event, so an account that may see nothing reaches a
// successful empty read while the control plane still holds other events.
func deleteEvent(t *testing.T, cluster *harness.Cluster, name string) {
	t.Helper()
	events := cluster.Dynamic.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).
		Namespace(harness.Namespace)
	if err := events.Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete event %s: %v", name, err)
	}
}

// directNames renders the events of one direct control-plane read.
func directNames(t *testing.T, decoded map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(decoded["events"])
	if err != nil {
		t.Fatalf("encode the direct events: %v", err)
	}
	var events []event
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatalf("decode the direct events: %v", err)
	}
	return names(events)
}

// streamFrame is one server-sent event of the stream.
type streamFrame struct {
	name string
	data map[string]any
}

// eventsOf decodes one frame's event list.
func eventsOf(t *testing.T, frame streamFrame) []event {
	t.Helper()
	raw, err := json.Marshal(frame.data["events"])
	if err != nil {
		t.Fatalf("encode the frame's events: %v", err)
	}
	var events []event
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatalf("decode the frame's events: %v", err)
	}
	return events
}

// startStream serves one front with a short event poll and signs the account
// in, answering the front and its cookies.
func startStream(t *testing.T, upstream *url.URL, username, password string) (*httptest.Server, http.Header) {
	t.Helper()
	server, err := bff.New(bff.Config{Upstream: upstream, PollInterval: 40 * time.Millisecond})
	if err != nil {
		t.Fatalf("build the streaming front: %v", err)
	}
	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)
	answer, body := do(t, front, http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"username":"`+username+`","password":"`+password+`"}`), nil)
	if answer.StatusCode != http.StatusOK {
		t.Fatalf("login %s through the streaming front = %d %s", username, answer.StatusCode, body)
	}
	cookies := http.Header{}
	pairs := make([]string, 0, 2)
	for _, cookie := range answer.Cookies() {
		pairs = append(pairs, cookie.Name+"="+cookie.Value)
	}
	cookies.Set("Cookie", strings.Join(pairs, "; "))
	return front, cookies
}

// openStream opens the event stream of one front.
func openStream(t *testing.T, server *httptest.Server, cookies http.Header) (*http.Response, *bufio.Reader) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/stream", nil)
	if err != nil {
		t.Fatalf("build the stream request: %v", err)
	}
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	client := &http.Client{Timeout: 20 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("open the stream: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		defer response.Body.Close()
		payload, _ := io.ReadAll(response.Body)
		t.Fatalf("open the stream = %d %s", response.StatusCode, payload)
	}
	return response, bufio.NewReader(response.Body)
}

// nextEvent reads one server-sent event.
func nextEvent(t *testing.T, reader *bufio.Reader) streamFrame {
	t.Helper()
	frame := streamFrame{data: map[string]any{}}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read the stream: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if frame.name != "" {
				return frame
			}
		case strings.HasPrefix(line, ":"):
			continue
		case strings.HasPrefix(line, "event: "):
			frame.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			payload := strings.TrimPrefix(line, "data: ")
			if err := json.Unmarshal([]byte(payload), &frame.data); err != nil {
				t.Fatalf("decode the stream frame %q: %v", payload, err)
			}
		}
	}
}
