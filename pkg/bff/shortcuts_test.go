package bff

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// pageOfItems answers a list read with one page of projections.
func pageOfItems(w http.ResponseWriter, _ *http.Request, items ...map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
}

// projected is one object as the read path returns it.
func projected(ref map[string]any, object map[string]any) map[string]any {
	return map[string]any{"ref": ref, "observedAt": "2026-03-01T11:59:00Z", "object": object}
}

// mediaApplication is the visible instance the shortcut cases pin.
func mediaApplication() map[string]any {
	return projected(
		map[string]any{"kind": "Application", "namespace": "default", "name": "media"},
		map[string]any{"metadata": map[string]any{
			"name": "media", "namespace": "default",
			"uid": "media-uid", "resourceVersion": "11",
		}},
	)
}

// applicationRead answers the authoritative single-object read pinning uses.
func applicationRead(instance map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(instance)
	}
}

// applicationMissing answers the single-object read for an invisible instance.
func applicationMissing(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"对象 Application/default/secret 不存在","stage":"read","retryable":false,"requiresUserAction":false,"sideEffects":"none"}}`))
}

// storedApplicationReference is the reference the pin writes from the
// authoritative application read.
func storedApplicationReference() map[string]any {
	return map[string]any{
		"group": "kos.tsic.top", "kind": "Application", "namespace": "default",
		"name": "media", "uid": "media-uid", "resourceVersion": "11",
	}
}

// desktopEntry is one stored shortcut with the given account as its owner.
func desktopEntry(name, owner string) map[string]any {
	return projected(
		map[string]any{"kind": "DesktopEntry", "namespace": "default", "name": name},
		map[string]any{
			"metadata": map[string]any{"name": name, "namespace": "default", "resourceVersion": "7"},
			"spec": map[string]any{
				"application": "media", "owner": owner, "displayName": "媒体库",
				"applicationRef": storedApplicationReference(),
			},
		},
	)
}

// legacyDesktopEntry is a stored shortcut that carries no application reference.
func legacyDesktopEntry(name, owner string) map[string]any {
	return projected(
		map[string]any{"kind": "DesktopEntry", "namespace": "default", "name": name},
		map[string]any{
			"metadata": map[string]any{"name": name, "namespace": "default", "resourceVersion": "7"},
			"spec":     map[string]any{"application": "media", "owner": owner, "displayName": "媒体库"},
		},
	)
}

// entryBody is one entry a browser submits.
func entryBody(name, application, owner string) map[string]any {
	return map[string]any{
		"apiVersion": "desktop.kos.tsic.top/v1",
		"kind":       "DesktopEntry",
		"metadata":   map[string]any{"name": name, "namespace": "default"},
		"spec":       map[string]any{"application": application, "owner": owner, "displayName": "媒体库"},
	}
}

// signedFrontAs signs the named account in over a control-plane double. The
// session reads the account back, so cases can run the same route as two
// different accounts.
func signedFrontAs(t *testing.T, account, role string, extra map[string]http.HandlerFunc) (*httptest.Server, http.Header, *fakeControlPlane) {
	t.Helper()
	routes := map[string]http.HandlerFunc{}
	for route, handler := range extra {
		routes[route] = handler
	}
	routes["POST /api/v1/auth/login"] = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"control-plane-session","username":"` + account + `","role":"` + role + `","mustChangePassword":false}`))
	}
	routes["GET /api/v1/auth/session"] = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"username":"` + account + `","role":"` + role + `"}`))
	}
	return signedFront(t, routes, nil)
}

// unsafeWrites returns every state-changing request the front submitted, apart
// from the fixture's own sign-in. A case asserting on it proves the complete
// write set, so an unexpected application, volume or second entry write cannot
// hide behind a per-class filter.
func unsafeWrites(fake *fakeControlPlane) []upstreamCall {
	writes := make([]upstreamCall, 0, len(fake.calls))
	for _, call := range fake.calls {
		if call.Method == http.MethodGet || call.Method == http.MethodHead {
			continue
		}
		if strings.HasPrefix(call.Path, "/api/v1/auth/") {
			continue
		}
		writes = append(writes, call)
	}
	return writes
}

// acceptsPin answers a create with the acceptance and the reference of the
// object the request named (KOSD-C-105).
func acceptsPin(w http.ResponseWriter, r *http.Request) {
	payload, _ := io.ReadAll(r.Body)
	object := map[string]any{}
	if err := json.Unmarshal(payload, &object); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	metadata, _ := object["metadata"].(map[string]any)
	name, _ := metadata["name"].(string)
	namespace, _ := metadata["namespace"].(string)
	if name == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"the entry body names no object","stage":"validate","retryable":false,"requiresUserAction":false,"sideEffects":"none"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accepted": true,
		"ref":      map[string]any{"kind": "DesktopEntry", "namespace": namespace, "name": name},
	})
}

// acceptsDelete answers a delete with the acceptance and the reference of the
// object the request addressed, but only when the write carries the stored
// version the caller read (KOSD-C-12).
func acceptsDelete(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("If-Match") != "7" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"conflict","message":"precondition required","stage":"write","retryable":false,"requiresUserAction":true,"sideEffects":"none"}}`))
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/resources/DesktopEntry/")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accepted": true,
		"ref":      map[string]any{"kind": "DesktopEntry", "namespace": r.URL.Query().Get("namespace"), "name": name},
	})
}

// storedEntry answers one entry read with the given owner.
func storedEntry(owner string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(desktopEntry("shortcut-own", owner))
	}
}

// entryRoutes is the control-plane double a write case runs against: one
// visible instance, one stored entry and the write answers.
func entryRoutes(owner string, post, remove, change http.HandlerFunc) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/Application/media":            applicationRead(mediaApplication()),
		"GET /api/v1/resources/DesktopEntry/shortcut-own":    storedEntry(owner),
		"POST /api/v1/resources/DesktopEntry":                post,
		"DELETE /api/v1/resources/DesktopEntry/shortcut-own": remove,
		"PUT /api/v1/resources/DesktopEntry/shortcut-own":    change,
	}
}

// onlyWrite returns the single write a case expects, and fails when any other
// state-changing request was submitted.
func onlyWrite(t *testing.T, fake *fakeControlPlane) upstreamCall {
	t.Helper()
	writes := unsafeWrites(fake)
	if len(writes) != 1 {
		t.Fatalf("writes = %+v, want exactly one", writes)
	}
	return writes[0]
}

// acceptedRef decodes the acceptance reference of one answer.
func acceptedRef(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	ref, _ := body["ref"].(map[string]any)
	if ref == nil {
		t.Fatalf("answer = %v, want the accepted reference", body)
	}
	return ref
}

// TestShortcuts__ListAnswersOnlyTheCallersOwnEntry checks DASH-TC-175 through
// the browser route: both accounts see the instance, but the read answers only
// the caller's own entries and names their identity, instance and label
// (DASH-AC-83, DASH-C-84).
func TestShortcuts__ListAnswersOnlyTheCallersOwnEntry(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/DesktopEntry": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, desktopEntry("shortcut-alice", "alice"), desktopEntry("shortcut-bob", "bob"))
		},
	}, nil)

	response, body := do(t, front, http.MethodGet, "/api/v1/desktop/shortcuts?namespace=default&application=media", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("shortcut read = %d %v, want the caller's own entries", response.StatusCode, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v, want only alice's own entry", body["items"])
	}
	item, _ := items[0].(map[string]any)
	if item["id"] != "shortcut-alice" || item["instanceRef"] != "default/media" || item["displayName"] != "媒体库" {
		t.Fatalf("item = %v, want the entry's identity, instance and label", item)
	}
}

// TestShortcuts__ListAnswersAnEmptyCollectionNotNil checks that no own entry is
// the empty collection, not null and not a failure (DASH-AC-83).
func TestShortcuts__ListAnswersAnEmptyCollectionNotNil(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/DesktopEntry": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r)
		},
	}, nil)

	response, body := do(t, front, http.MethodGet, "/api/v1/desktop/shortcuts?namespace=default&application=media", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("shortcut read = %d %v, want an empty answer", response.StatusCode, body)
	}
	items, found := body["items"].([]any)
	if !found || items == nil || len(items) != 0 {
		t.Fatalf("items = %v (found %v), want the non-nil empty collection", body["items"], found)
	}
}

// TestShortcuts__ListReportsASourceFailureInsteadOfAnEmptyCollection checks
// that a source the front cannot read answers its refusal, not the empty list
// that means "no own entry" (DASH-AC-83, DASH-C-84).
func TestShortcuts__ListReportsASourceFailureInsteadOfAnEmptyCollection(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/DesktopEntry": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"database_unavailable","message":"控制面数据库暂不可用，请稍后重试","stage":"read","retryable":true,"requiresUserAction":false,"sideEffects":"none"}}`))
		},
	}, nil)

	response, body := do(t, front, http.MethodGet, "/api/v1/desktop/shortcuts?namespace=default&application=media", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("shortcut read = %d %v, want the source's refusal", response.StatusCode, body)
	}
	failure, _ := body["error"].(map[string]any)
	if failure["code"] != "database_unavailable" {
		t.Fatalf("refusal = %v, want the control plane's own code", failure)
	}
}

// TestShortcuts__SessionSourceFailureKeepsItsClass checks that a session read
// which is temporarily unavailable is answered as that failure, not as an
// ended session and not as an empty answer; only the control plane's own 401
// ends the session (KOSD-C-12, DASH-C-84).
func TestShortcuts__SessionSourceFailureKeepsItsClass(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   int
		code   string
	}{
		{
			name: "source unavailable", status: http.StatusServiceUnavailable,
			body: `{"error":{"code":"database_unavailable","message":"控制面数据库暂不可用，请稍后重试","stage":"read","retryable":true,"requiresUserAction":false,"sideEffects":"none"}}`,
			want: http.StatusServiceUnavailable, code: "database_unavailable",
		},
		{
			name: "session ended", status: http.StatusUnauthorized,
			body: `{"error":{"code":"unauthenticated","message":"会话无效或已过期","stage":"authorize","retryable":false,"requiresUserAction":true,"sideEffects":"none"}}`,
			want: http.StatusUnauthorized, code: "unauthenticated",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
				"GET /api/v1/auth/session": func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(testCase.status)
					_, _ = w.Write([]byte(testCase.body))
				},
			}, nil)

			response, body := do(t, front, http.MethodGet, "/api/v1/desktop/shortcuts?namespace=default&application=media", cookies.Get("Cookie"), nil)
			if response.StatusCode != testCase.want {
				t.Fatalf("shortcut read = %d %v, want %d", response.StatusCode, body, testCase.want)
			}
			failure, _ := body["error"].(map[string]any)
			if failure["code"] != testCase.code {
				t.Fatalf("refusal = %v, want the %q class", failure, testCase.code)
			}

			page, pageBody := do(t, front, http.MethodGet, "/api/v1/desktop", cookies.Get("Cookie"), nil)
			if page.StatusCode != testCase.want {
				t.Fatalf("desktop page = %d %v, want %d", page.StatusCode, pageBody, testCase.want)
			}
		})
	}
}

// TestShortcuts__PinStampsTheSessionAccount checks DASH-TC-173's write side:
// the browser names the instance, the front stamps the session account as the
// entry's owner whatever the body says, the acceptance carries the reference of
// the exact object it wrote, and no other write is submitted (DASH-AC-81,
// DASH-C-82, KOSD-C-105).
func TestShortcuts__PinStampsTheSessionAccount(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/Application/media": applicationRead(mediaApplication()),
		"POST /api/v1/resources/DesktopEntry":     acceptsPin,
	}, nil)

	response, body := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		entryBody("shortcut-new", "media", "bob"))
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("pin = %d %v, want the control plane's acceptance", response.StatusCode, body)
	}
	ref := acceptedRef(t, body)
	if ref["kind"] != "DesktopEntry" || ref["namespace"] != "default" || ref["name"] != "shortcut-new" {
		t.Fatalf("accepted reference = %v, want the exact pinned object", ref)
	}

	write := onlyWrite(t, fake)
	if write.Method != http.MethodPost || write.Path != "/api/v1/resources/DesktopEntry" {
		t.Fatalf("write = %s %s, want one create of the entry class", write.Method, write.Path)
	}
	if !strings.Contains(write.Body, `"owner":"alice"`) || strings.Contains(write.Body, `"owner":"bob"`) {
		t.Fatalf("write body = %s, want the session account as owner", write.Body)
	}
	if !strings.Contains(write.Body, `"application":"media"`) || !strings.Contains(write.Body, `"name":"shortcut-new"`) {
		t.Fatalf("write body = %s, want the named target", write.Body)
	}
	written := map[string]any{}
	if err := json.Unmarshal([]byte(write.Body), &written); err != nil {
		t.Fatalf("decode the written entry: %v", err)
	}
	spec, _ := written["spec"].(map[string]any)
	if reference, _ := spec["applicationRef"].(map[string]any); !reflect.DeepEqual(reference, storedApplicationReference()) {
		t.Fatalf("written applicationRef = %v, want the authoritative reference %v", reference, storedApplicationReference())
	}
}

// TestShortcuts__PinRefusesAnInvisibleInstance checks that pinning is limited
// to an instance the session can see, and an invisible one submits nothing
// (DASH-AC-81, DASH-C-82).
func TestShortcuts__PinRefusesAnInvisibleInstance(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application/secret": applicationMissing,
		"POST /api/v1/resources/DesktopEntry":      acceptsPin,
	}, nil)

	response, body := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		entryBody("shortcut-secret", "secret", ""))
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("pin of an invisible instance = %d %v, want %d", response.StatusCode, body, http.StatusNotFound)
	}
	if writes := unsafeWrites(fake); len(writes) != 0 {
		t.Fatalf("entry writes = %+v, want nothing written for an invisible instance", writes)
	}
}

// TestShortcuts__ExecutionUnavailableSubmitsOnce checks KOSD-C-104's accepted
// path being unavailable: the 503 travels back with its own code, exactly one
// write was attempted and nothing falls back to another identity or retries
// (KOSD-C-103, KOSD-C-104).
func TestShortcuts__ExecutionUnavailableSubmitsOnce(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/Application/media": applicationRead(mediaApplication()),
		"POST /api/v1/resources/DesktopEntry": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"extension_write_unavailable","message":"执行路径暂不可用，请稍后重试","stage":"apply","retryable":true,"requiresUserAction":false,"sideEffects":"none"}}`))
		},
	}, nil)

	response, body := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		entryBody("shortcut-new", "media", ""))
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("pin with an unavailable execution path = %d %v, want %d", response.StatusCode, body, http.StatusServiceUnavailable)
	}
	if code, _ := body["error"].(map[string]any)["code"]; code != "extension_write_unavailable" {
		t.Fatalf("refusal = %v, want the control plane's own code", body)
	}
	if writes := unsafeWrites(fake); len(writes) != 1 || writes[0].Method != http.MethodPost {
		t.Fatalf("entry writes = %+v, want exactly one attempted create", writes)
	}
}

// TestShortcuts__AcceptedWriteIsNotAFormalResult checks the difference
// KOSD-C-105 draws: a 202 acceptance alone does not make the shortcut appear in
// the account's entries; only the stored object does.
func TestShortcuts__AcceptedWriteIsNotAFormalResult(t *testing.T) {
	front, cookies, _ := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/Application/media": applicationRead(mediaApplication()),
		"GET /api/v1/resources/DesktopEntry": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r)
		},
		"POST /api/v1/resources/DesktopEntry": acceptsPin,
	}, nil)

	if response, body := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		entryBody("shortcut-new", "media", "")); response.StatusCode != http.StatusAccepted {
		t.Fatalf("pin = %d %v, want an acceptance", response.StatusCode, body)
	}
	response, body := do(t, front, http.MethodGet, "/api/v1/desktop/shortcuts?namespace=default&application=media", cookies.Get("Cookie"), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("shortcut read = %d %v, want the account's entries", response.StatusCode, body)
	}
	if items, _ := body["items"].([]any); len(items) != 0 {
		t.Fatalf("items = %v, want no formal entry from an acceptance alone", body["items"])
	}
}

// TestShortcuts__WriteRefusesAnotherAccountsEntry checks that only the account
// that pinned an entry may change or remove it, in both directions, and the
// refusal submits no write of its own (DASH-AC-83, DASH-C-82).
func TestShortcuts__WriteRefusesAnotherAccountsEntry(t *testing.T) {
	for _, intruder := range []string{"alice", "bob"} {
		for _, testCase := range []struct {
			name   string
			method string
			body   map[string]any
		}{
			{name: "remove", method: http.MethodDelete},
			{name: "change", method: http.MethodPut, body: entryBody("shortcut-own", "media", intruder)},
		} {
			t.Run(intruder+"/"+testCase.name, func(t *testing.T) {
				owner := "bob"
				if intruder == "bob" {
					owner = "alice"
				}
				front, cookies, fake := signedFrontAs(t, intruder, "Owner", entryRoutes(owner, acceptsPin, acceptsDelete, acceptsDelete))
				response, body := doWrite(t, front, cookies, testCase.method,
					"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
					testCase.body)
				if response.StatusCode != http.StatusForbidden {
					t.Fatalf("write to another account's entry = %d %v, want %d", response.StatusCode, body, http.StatusForbidden)
				}
				if writes := unsafeWrites(fake); len(writes) != 0 {
					t.Fatalf("entry writes = %+v, want nothing submitted for another account's entry", writes)
				}
			})
		}
	}
}

// TestShortcuts__OwnerlessEntryWriteIsDecidedByTheControlPlane checks the
// upgrade rule: an entry with no owner is not converted into anyone's shortcut
// by the front, and its writes are left to the control plane's own rule
// (KOSD-C-60) instead of being blocked locally (DASH-C-82, DASH-C-84).
func TestShortcuts__OwnerlessEntryWriteIsDecidedByTheControlPlane(t *testing.T) {
	refusedToMember := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"permission_denied","message":"the declaration does not let Member write DesktopEntry","stage":"authorize","retryable":false,"requiresUserAction":false,"sideEffects":"none"}}`))
	}
	acceptedPUT := func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Match") != "7" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accepted": true,
			"ref":      map[string]any{"kind": "DesktopEntry", "namespace": "default", "name": "shortcut-own"},
		})
	}
	t.Run("a member is refused by the control plane", func(t *testing.T) {
		front, cookies, fake := signedFrontAs(t, "member", "Member", entryRoutes("", acceptsPin, refusedToMember, refusedToMember))
		response, body := doWrite(t, front, cookies, http.MethodDelete,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default", nil)
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("remove = %d %v, want %d", response.StatusCode, body, http.StatusForbidden)
		}
		message, _ := body["error"].(map[string]any)["message"].(string)
		if message != "the declaration does not let Member write DesktopEntry" {
			t.Fatalf("refusal = %q, want the control plane's own message, not a local block", message)
		}
		write := onlyWrite(t, fake)
		if write.Method != http.MethodDelete || write.Header.Get("If-Match") != "7" {
			t.Fatalf("write = %s %s If-Match %q, want the delete bound to the read version", write.Method, write.Path, write.Header.Get("If-Match"))
		}
	})
	t.Run("the global Owner removes it", func(t *testing.T) {
		front, cookies, fake := signedFrontAs(t, "owner", "Owner", entryRoutes("", acceptsPin, acceptsDelete, acceptsDelete))
		response, body := doWrite(t, front, cookies, http.MethodDelete,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default", nil)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("remove = %d %v, want the control plane's acceptance", response.StatusCode, body)
		}
		ref := acceptedRef(t, body)
		if ref["name"] != "shortcut-own" {
			t.Fatalf("accepted reference = %v, want the exact removed object", ref)
		}
		if writes := unsafeWrites(fake); len(writes) != 1 || writes[0].Header.Get("If-Match") != "7" {
			t.Fatalf("entry writes = %+v, want one delete carrying the read version", writes)
		}
	})
	t.Run("a body naming an owner is refused", func(t *testing.T) {
		front, cookies, fake := signedFront(t, entryRoutes("", acceptsPin, acceptsDelete, acceptedPUT), nil)
		response, body := doWrite(t, front, cookies, http.MethodPut,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
			entryBody("shortcut-own", "media", "bob"))
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("change claiming an owner = %d %v, want %d", response.StatusCode, body, http.StatusForbidden)
		}
		if writes := unsafeWrites(fake); len(writes) != 0 {
			t.Fatalf("entry writes = %+v, want no write that claims an owner-less entry", writes)
		}
	})
	t.Run("a change without an owner is forwarded", func(t *testing.T) {
		front, cookies, fake := signedFront(t, entryRoutes("", acceptsPin, acceptsDelete, acceptedPUT), nil)
		response, body := doWrite(t, front, cookies, http.MethodPut,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
			entryBody("shortcut-own", "media", ""))
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("change = %d %v, want the control plane's acceptance", response.StatusCode, body)
		}
		write := onlyWrite(t, fake)
		if write.Method != http.MethodPut || write.Header.Get("If-Match") != "7" {
			t.Fatalf("write = %s If-Match %q, want the change bound to the read version", write.Method, write.Header.Get("If-Match"))
		}
		if strings.Contains(write.Body, `"owner":"alice"`) || strings.Contains(write.Body, `"owner":"bob"`) {
			t.Fatalf("write body = %s, want no owner forced onto an owner-less entry", write.Body)
		}
	})
}

// TestShortcuts__RemoveDeletesTheCallersEntry checks that removing an own entry
// carries the version the caller read, names exactly the selected entry, is the
// only write submitted, and reports the accepted reference of that entry
// (DASH-AC-81, KOSD-C-12, KOSD-C-105).
func TestShortcuts__RemoveDeletesTheCallersEntry(t *testing.T) {
	front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, acceptsDelete), nil)

	response, body := doWrite(t, front, cookies, http.MethodDelete,
		"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default", nil)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("remove = %d %v, want the control plane's acceptance", response.StatusCode, body)
	}
	ref := acceptedRef(t, body)
	if ref["name"] != "shortcut-own" || ref["namespace"] != "default" {
		t.Fatalf("accepted reference = %v, want the exact removed object", ref)
	}
	write := onlyWrite(t, fake)
	if write.Method != http.MethodDelete || write.Path != "/api/v1/resources/DesktopEntry/shortcut-own" {
		t.Fatalf("write = %s %s, want one delete of the selected entry", write.Method, write.Path)
	}
	if write.Header.Get("If-Match") != "7" {
		t.Fatalf("delete precondition = %q, want the version the caller read", write.Header.Get("If-Match"))
	}
	if write.Query.Get("namespace") != "default" {
		t.Fatalf("delete query = %v, want the entry's namespace", write.Query)
	}
}

// TestShortcuts__RemoveConflictIsNotACompletion checks that a stored version
// the caller did not see is answered as the control plane's conflict: the
// write is attempted once and no success is reported (DASH-AC-81, KOSD-C-12).
func TestShortcuts__RemoveConflictIsNotACompletion(t *testing.T) {
	routes := entryRoutes("alice", acceptsPin, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"conflict","message":"对象已被修改","stage":"write","retryable":false,"requiresUserAction":true,"sideEffects":"none"}}`))
	}, acceptsDelete)
	front, cookies, fake := signedFront(t, routes, nil)

	response, body := doWrite(t, front, cookies, http.MethodDelete,
		"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default", nil)
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("conflicting remove = %d %v, want %d", response.StatusCode, body, http.StatusConflict)
	}
	if body["accepted"] == true {
		t.Fatalf("answer = %v, want no success for a conflict", body)
	}
	if writes := unsafeWrites(fake); len(writes) != 1 {
		t.Fatalf("entry writes = %+v, want exactly one attempted delete", writes)
	}
}

// TestShortcuts__ChangeKeepsTheEntryWithItsOwner checks that a change to an own
// entry keeps it owned by the session account, addresses exactly that entry,
// carries its version, and is the only write submitted (DASH-AC-81,
// DASH-C-82, KOSD-C-12).
func TestShortcuts__ChangeKeepsTheEntryWithItsOwner(t *testing.T) {
	change := func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Match") != "7" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accepted": true,
			"ref":      map[string]any{"kind": "DesktopEntry", "namespace": "default", "name": "shortcut-own"},
		})
	}
	front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, change), nil)

	body := entryBody("shortcut-own", "media", "bob")
	body["spec"].(map[string]any)["applicationRef"] = map[string]any{
		"group": "kos.tsic.top", "kind": "Application", "namespace": "default",
		"name": "media", "uid": "newer-uid", "resourceVersion": "99",
	}
	response, body := doWrite(t, front, cookies, http.MethodPut,
		"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		body)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("change = %d %v, want the control plane's acceptance", response.StatusCode, body)
	}
	write := onlyWrite(t, fake)
	if write.Method != http.MethodPut || write.Path != "/api/v1/resources/DesktopEntry/shortcut-own" {
		t.Fatalf("write = %s %s, want one change of the selected entry", write.Method, write.Path)
	}
	if write.Header.Get("If-Match") != "7" {
		t.Fatalf("change precondition = %q, want the version the caller read", write.Header.Get("If-Match"))
	}
	if !strings.Contains(write.Body, `"owner":"alice"`) || strings.Contains(write.Body, `"owner":"bob"`) {
		t.Fatalf("write body = %s, want the entry kept with its owning account", write.Body)
	}
	if !strings.Contains(write.Body, `"name":"shortcut-own"`) {
		t.Fatalf("write body = %s, want the addressed entry's identity", write.Body)
	}
	written := map[string]any{}
	if err := json.Unmarshal([]byte(write.Body), &written); err != nil {
		t.Fatalf("decode the written entry: %v", err)
	}
	spec, _ := written["spec"].(map[string]any)
	if reference, _ := spec["applicationRef"].(map[string]any); !reflect.DeepEqual(reference, storedApplicationReference()) {
		t.Fatalf("written applicationRef = %v, want the stored reference %v", reference, storedApplicationReference())
	}
}

// acceptsChange answers a PUT with the acceptance of the object the request
// addressed when it carries the stored version the caller read.
func acceptsChange(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("If-Match") != "7" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"conflict","message":"precondition required","stage":"write","retryable":false,"requiresUserAction":true,"sideEffects":"none"}}`))
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/resources/DesktopEntry/")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accepted": true,
		"ref":      map[string]any{"kind": "DesktopEntry", "namespace": r.URL.Query().Get("namespace"), "name": name},
	})
}

// TestShortcuts__PinWritesTheAuthoritativeReferenceOverTheBrowserBody checks
// that pinning ignores any reference the browser submits and builds
// spec.applicationRef from the authoritative Application read (DASH-C-30,
// KOSD-C-104).
func TestShortcuts__PinWritesTheAuthoritativeReferenceOverTheBrowserBody(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application/media": applicationRead(mediaApplication()),
		"POST /api/v1/resources/DesktopEntry":     acceptsPin,
	}, nil)

	body := entryBody("shortcut-new", "media", "bob")
	body["spec"].(map[string]any)["applicationRef"] = map[string]any{
		"group": "other.example.test", "kind": "Volume", "namespace": "other",
		"name": "forged", "uid": "forged-uid", "resourceVersion": "99",
	}
	response, answer := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default", body)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("pin = %d %v, want the control plane's acceptance", response.StatusCode, answer)
	}

	write := onlyWrite(t, fake)
	written := map[string]any{}
	if err := json.Unmarshal([]byte(write.Body), &written); err != nil {
		t.Fatalf("decode the written entry: %v", err)
	}
	spec, _ := written["spec"].(map[string]any)
	if spec["owner"] != "alice" {
		t.Fatalf("written owner = %v, want the session account", spec["owner"])
	}
	if spec["application"] != "media" {
		t.Fatalf("written application = %v, want the verified application name", spec["application"])
	}
	if reference, _ := spec["applicationRef"].(map[string]any); !reflect.DeepEqual(reference, storedApplicationReference()) {
		t.Fatalf("written applicationRef = %v, want the authoritative reference %v", reference, storedApplicationReference())
	}
}

// TestShortcuts__PinFailsWithoutAnAuthoritativeBasis checks that a pin refuses
// to write a reference when the authoritative Application read carries no UID
// or resourceVersion (DASH-C-30).
func TestShortcuts__PinFailsWithoutAnAuthoritativeBasis(t *testing.T) {
	incomplete := projected(
		map[string]any{"kind": "Application", "namespace": "default", "name": "media"},
		map[string]any{"metadata": map[string]any{"name": "media", "namespace": "default"}},
	)
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application/media": applicationRead(incomplete),
		"POST /api/v1/resources/DesktopEntry":     acceptsPin,
	}, nil)

	response, answer := doWrite(t, front, cookies, http.MethodPost,
		"/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		entryBody("shortcut-new", "media", ""))
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("pin without an authoritative basis = %d %v, want %d", response.StatusCode, answer, http.StatusBadGateway)
	}
	if writes := unsafeWrites(fake); len(writes) != 0 {
		t.Fatalf("entry writes = %+v, want nothing written without a complete reference", writes)
	}
}

// TestShortcuts__ChangeRefusesToRebindTheApplication checks that an ordinary
// update may not point an existing shortcut at another application: rebinding
// requires removing and pinning again (DASH-C-30).
func TestShortcuts__ChangeRefusesToRebindTheApplication(t *testing.T) {
	front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, acceptsChange), nil)

	response, answer := doWrite(t, front, cookies, http.MethodPut,
		"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		entryBody("shortcut-own", "files", ""))
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("rebinding update = %d %v, want %d", response.StatusCode, answer, http.StatusConflict)
	}
	if writes := unsafeWrites(fake); len(writes) != 0 {
		t.Fatalf("entry writes = %+v, want no write that rebinds the entry", writes)
	}
}

// TestShortcuts__ChangeOfLegacyEntryDoesNotAddAReference checks that an
// ordinary update of an entry without a stored reference cannot smuggle one in
// from the browser (DASH-C-30, ADR-059).
func TestShortcuts__ChangeOfLegacyEntryDoesNotAddAReference(t *testing.T) {
	routes := entryRoutes("alice", acceptsPin, acceptsDelete, acceptsChange)
	routes["GET /api/v1/resources/DesktopEntry/shortcut-own"] = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(legacyDesktopEntry("shortcut-own", "alice"))
	}
	front, cookies, fake := signedFront(t, routes, nil)

	body := entryBody("shortcut-own", "media", "bob")
	body["spec"].(map[string]any)["applicationRef"] = storedApplicationReference()
	response, answer := doWrite(t, front, cookies, http.MethodPut,
		"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		body)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("legacy change = %d %v, want the control plane's acceptance", response.StatusCode, answer)
	}
	write := onlyWrite(t, fake)
	written := map[string]any{}
	if err := json.Unmarshal([]byte(write.Body), &written); err != nil {
		t.Fatalf("decode the written entry: %v", err)
	}
	spec, _ := written["spec"].(map[string]any)
	if _, found := spec["applicationRef"]; found {
		t.Fatalf("written spec = %v, want no reference added to a legacy entry", spec)
	}
	if spec["owner"] != "alice" || spec["application"] != "media" {
		t.Fatalf("written spec = %v, want the owner and application preserved", spec)
	}
}

// TestShortcuts__WriteRefusesANonObjectBody checks that a body which is not a
// JSON object is refused with the control plane's error shape and never
// forwarded (DASH-C-82).
func TestShortcuts__WriteRefusesANonObjectBody(t *testing.T) {
	bodies := map[string]string{
		"null":   `null`,
		"array":  `[{"metadata":{"name":"shortcut-new"}}]`,
		"scalar": `"shortcut-new"`,
	}
	for name, payload := range bodies {
		t.Run(name, func(t *testing.T) {
			front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, acceptsDelete), nil)
			for _, method := range []string{http.MethodPost, http.MethodPut} {
				path := "/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default"
				if method == http.MethodPut {
					path = "/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default"
				}
				response, body := doWriteRaw(t, front, cookies, method, path, payload)
				if response.StatusCode != http.StatusBadRequest {
					t.Fatalf("%s %s = %d %v, want %d", method, name, response.StatusCode, body, http.StatusBadRequest)
				}
				failure, _ := body["error"].(map[string]any)
				if failure["code"] != "invalid_request" || failure["stage"] != "validate" {
					t.Fatalf("refusal = %v, want invalid_request in validate", failure)
				}
			}
			if writes := unsafeWrites(fake); len(writes) != 0 {
				t.Fatalf("entry writes = %+v, want no forwarded write", writes)
			}
		})
	}
}

// TestShortcuts__VersionConditionMustMatchTheReadVersion checks the version
// rule: a condition that does not name the version the ownership check read is
// refused before anything is submitted, a matching or defaulted condition is
// forwarded, and a conflict the control plane answers after the read travels
// back untouched and once (KOSD-C-12, DASH-C-82).
func TestShortcuts__VersionConditionMustMatchTheReadVersion(t *testing.T) {
	conflict := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"conflict","message":"对象已被其他写入修改","stage":"write","retryable":false,"requiresUserAction":true,"sideEffects":"none"}}`))
	}
	t.Run("a stale delete condition is not submitted", func(t *testing.T) {
		front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, acceptsDelete), nil)
		response, body := doWriteWith(t, front, cookies, http.MethodDelete,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
			nil, map[string]string{"If-Match": "5"})
		if response.StatusCode != http.StatusConflict {
			t.Fatalf("stale remove = %d %v, want %d", response.StatusCode, body, http.StatusConflict)
		}
		if code, _ := body["error"].(map[string]any)["code"]; code != "conflict" {
			t.Fatalf("refusal = %v, want the conflict class", body)
		}
		if writes := unsafeWrites(fake); len(writes) != 0 {
			t.Fatalf("writes = %+v, want nothing submitted for a stale condition", writes)
		}
	})
	t.Run("a stale update body version is not submitted", func(t *testing.T) {
		front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, acceptsDelete), nil)
		body := entryBody("shortcut-own", "media", "")
		body["metadata"].(map[string]any)["resourceVersion"] = "5"
		response, answer := doWriteWith(t, front, cookies, http.MethodPut,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
			body, nil)
		if response.StatusCode != http.StatusConflict {
			t.Fatalf("stale change = %d %v, want %d", response.StatusCode, answer, http.StatusConflict)
		}
		if writes := unsafeWrites(fake); len(writes) != 0 {
			t.Fatalf("writes = %+v, want nothing submitted for a stale body version", writes)
		}
	})
	t.Run("a matching condition still writes", func(t *testing.T) {
		front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, acceptsDelete), nil)
		response, body := doWriteWith(t, front, cookies, http.MethodDelete,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
			nil, map[string]string{"If-Match": "7"})
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("matching remove = %d %v, want the control plane's acceptance", response.StatusCode, body)
		}
		if write := onlyWrite(t, fake); write.Header.Get("If-Match") != "7" {
			t.Fatalf("forwarded condition = %q, want the caller's matching version", write.Header.Get("If-Match"))
		}
	})
	t.Run("a conditionless write is bound to the read version", func(t *testing.T) {
		front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, acceptsDelete, acceptsDelete), nil)
		response, body := doWrite(t, front, cookies, http.MethodDelete,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default", nil)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("remove = %d %v, want the control plane's acceptance", response.StatusCode, body)
		}
		if write := onlyWrite(t, fake); write.Header.Get("If-Match") != "7" {
			t.Fatalf("forwarded condition = %q, want the version the ownership check read", write.Header.Get("If-Match"))
		}
	})
	t.Run("a conflict the control plane answers after the read travels back", func(t *testing.T) {
		front, cookies, fake := signedFront(t, entryRoutes("alice", acceptsPin, conflict, conflict), nil)
		response, body := doWriteWith(t, front, cookies, http.MethodDelete,
			"/api/v1/resources/DesktopEntry/shortcut-own?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
			nil, map[string]string{"If-Match": "7"})
		if response.StatusCode != http.StatusConflict {
			t.Fatalf("upstream conflict = %d %v, want %d", response.StatusCode, body, http.StatusConflict)
		}
		message, _ := body["error"].(map[string]any)["message"].(string)
		if message != "对象已被其他写入修改" {
			t.Fatalf("refusal = %q, want the control plane's own conflict, not a local answer", message)
		}
		if writes := unsafeWrites(fake); len(writes) != 1 {
			t.Fatalf("writes = %+v, want exactly one attempt and no retry", writes)
		}
	})
}

// TestShortcuts__SetWriteRefusesTheEntryClass checks the collection write path:
// a desired set that carries a desktop entry is refused before anything is
// forwarded, a set the front cannot read is refused rather than guessed at, and
// a set of other classes is forwarded byte for byte (DASH-C-82).
func TestShortcuts__SetWriteRefusesTheEntryClass(t *testing.T) {
	acceptSet := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}
	setRoutes := func(path string) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{"POST " + path: acceptSet}
	}
	for _, path := range []string{"/api/v1/plan-requests", "/api/v1/apply-requests"} {
		t.Run(path+"/entry refused", func(t *testing.T) {
			front, cookies, fake := signedFront(t, setRoutes(path), nil)
			response, body := doWrite(t, front, cookies, http.MethodPost, path, map[string]any{
				"objects": []map[string]any{entryBody("shortcut-new", "media", "bob")},
			})
			if response.StatusCode != http.StatusForbidden {
				t.Fatalf("set write with an entry = %d %v, want %d", response.StatusCode, body, http.StatusForbidden)
			}
			if writes := unsafeWrites(fake); len(writes) != 0 {
				t.Fatalf("writes = %+v, want the set refused before forwarding", writes)
			}
		})
		t.Run(path+"/unreadable set refused", func(t *testing.T) {
			front, cookies, fake := signedFront(t, setRoutes(path), nil)
			for name, payload := range map[string]string{
				"invalid json":  `{"objects":[`,
				"wrong shape":   `{"objects":{"kind":"Application"}}`,
				"not an object": `{"objects":["Application"]}`,
			} {
				response, body := doWriteRaw(t, front, cookies, http.MethodPost, path, payload)
				if response.StatusCode != http.StatusBadRequest {
					t.Fatalf("%s = %d %v, want %d", name, response.StatusCode, body, http.StatusBadRequest)
				}
			}
			if writes := unsafeWrites(fake); len(writes) != 0 {
				t.Fatalf("writes = %+v, want an unreadable set refused before forwarding", writes)
			}
		})
		t.Run(path+"/oversized set refused", func(t *testing.T) {
			front, cookies, fake := signedFront(t, setRoutes(path), nil)
			oversized := `{"objects":[{"apiVersion":"kos.tsic.top/v1beta1","kind":"Application","metadata":{"name":"media","namespace":"default"},"spec":{"blob":"` + strings.Repeat("x", maxBodyBytes) + `"}}]}`
			response, body := doWriteRaw(t, front, cookies, http.MethodPost, path, oversized)
			if response.StatusCode != http.StatusBadRequest {
				t.Fatalf("oversized set = %d %v, want %d", response.StatusCode, body, http.StatusBadRequest)
			}
			if writes := unsafeWrites(fake); len(writes) != 0 {
				t.Fatalf("writes = %+v, want an oversized set refused rather than forwarded truncated", writes)
			}
		})
	}
	t.Run("a set of other classes is forwarded byte for byte", func(t *testing.T) {
		front, cookies, fake := signedFront(t, setRoutes("/api/v1/apply-requests"), nil)
		payload := `{"objects":[{"apiVersion":"kos.tsic.top/v1beta1","kind":"Application","metadata":{"name":"media","namespace":"default"}}]}`
		response, body := doWriteRaw(t, front, cookies, http.MethodPost, "/api/v1/apply-requests", payload)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("set write without an entry = %d %v, want it forwarded", response.StatusCode, body)
		}
		write := onlyWrite(t, fake)
		if write.Path != "/api/v1/apply-requests" || write.Body != payload {
			t.Fatalf("forwarded set = %s %s, want the submitted bytes unchanged", write.Path, write.Body)
		}
	})
	t.Run("a same-named kind of another group is forwarded", func(t *testing.T) {
		front, cookies, fake := signedFront(t, setRoutes("/api/v1/apply-requests"), nil)
		response, body := doWrite(t, front, cookies, http.MethodPost, "/api/v1/apply-requests", map[string]any{
			"objects": []map[string]any{{
				"apiVersion": "other.example.test/v1", "kind": "DesktopEntry",
				"metadata": map[string]any{"name": "shortcut-new", "namespace": "default"},
			}},
		})
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("other extension's class = %d %v, want it forwarded", response.StatusCode, body)
		}
		if writes := unsafeWrites(fake); len(writes) != 1 {
			t.Fatalf("writes = %+v, want the other class forwarded once", writes)
		}
	})
}

// TestShortcuts__WriteNeedsTheCSRFToken// TestShortcuts__OtherGroupEntryClassIsForwarded checks the class guard: the
// route's kind is not the class, so a same-named kind in another API group
// reaches the control plane exactly as submitted — no dashboard read, no owner
// rewrite, no version guard (DASH-C-82, KOSD-C-19).
func TestShortcuts__OtherGroupEntryClassIsForwarded(t *testing.T) {
	foreign := "other.example.test/v1"
	accept := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}
	routes := map[string]http.HandlerFunc{
		"POST /api/v1/resources/DesktopEntry":              accept,
		"PUT /api/v1/resources/DesktopEntry/shortcut-x":    accept,
		"DELETE /api/v1/resources/DesktopEntry/shortcut-x": accept,
	}
	noDashboardRead := func(t *testing.T, fake *fakeControlPlane) {
		t.Helper()
		for _, call := range fake.calls {
			if call.Method != http.MethodGet {
				continue
			}
			if call.Path == "/api/v1/resources/Application" || strings.HasPrefix(call.Path, "/api/v1/resources/DesktopEntry") {
				t.Fatalf("dashboard read %s %s, want the other class forwarded untouched", call.Method, call.Path)
			}
		}
	}
	t.Run("create", func(t *testing.T) {
		front, cookies, fake := signedFront(t, routes, nil)
		payload := `{"apiVersion":"` + foreign + `","kind":"DesktopEntry","metadata":{"name":"shortcut-x","namespace":"default"},"spec":{"owner":"bob"}}`
		response, body := doWriteRaw(t, front, cookies, http.MethodPost,
			"/api/v1/resources/DesktopEntry?apiVersion="+url.QueryEscape(foreign)+"&namespace=default", payload)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("other group create = %d %v, want %d", response.StatusCode, body, http.StatusAccepted)
		}
		write := onlyWrite(t, fake)
		if write.Path != "/api/v1/resources/DesktopEntry" || write.Body != payload {
			t.Fatalf("forwarded create = %s %s, want the submitted bytes unchanged", write.Path, write.Body)
		}
		noDashboardRead(t, fake)
	})
	t.Run("update", func(t *testing.T) {
		front, cookies, fake := signedFront(t, routes, nil)
		payload := `{"apiVersion":"` + foreign + `","kind":"DesktopEntry","metadata":{"name":"shortcut-x","namespace":"default","resourceVersion":"5"},"spec":{"owner":"bob"}}`
		response, body := doWriteRaw(t, front, cookies, http.MethodPut,
			"/api/v1/resources/DesktopEntry/shortcut-x?apiVersion="+url.QueryEscape(foreign)+"&namespace=default", payload)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("other group update = %d %v, want %d", response.StatusCode, body, http.StatusAccepted)
		}
		write := onlyWrite(t, fake)
		if write.Path != "/api/v1/resources/DesktopEntry/shortcut-x" || write.Body != payload {
			t.Fatalf("forwarded update = %s %s, want the submitted bytes unchanged", write.Path, write.Body)
		}
		if write.Header.Get("If-Match") != "" {
			t.Fatalf("forwarded condition = %q, want no dashboard version guard", write.Header.Get("If-Match"))
		}
		noDashboardRead(t, fake)
	})
	t.Run("delete", func(t *testing.T) {
		front, cookies, fake := signedFront(t, routes, nil)
		response, body := doWrite(t, front, cookies, http.MethodDelete,
			"/api/v1/resources/DesktopEntry/shortcut-x?apiVersion="+url.QueryEscape(foreign)+"&namespace=default", nil)
		if response.StatusCode != http.StatusAccepted {
			t.Fatalf("other group delete = %d %v, want %d", response.StatusCode, body, http.StatusAccepted)
		}
		write := onlyWrite(t, fake)
		if write.Path != "/api/v1/resources/DesktopEntry/shortcut-x" || write.Header.Get("If-Match") != "" {
			t.Fatalf("forwarded delete = %s If-Match %q, want the untouched request", write.Path, write.Header.Get("If-Match"))
		}
		noDashboardRead(t, fake)
	})
}

// TestShortcuts__ClassProbeUsesTheControlPlanesKeys checks that the class probe
// reads the body exactly as the control plane does: the `apiVersion` key as a
// string. A spelling the control plane does not read cannot turn a write of
// this product's class into another group's and skip the dashboard guard
// (DASH-C-82, KOSD-C-19).
func TestShortcuts__ClassProbeUsesTheControlPlanesKeys(t *testing.T) {
	fields := map[string]string{
		"case variant": `"APIVersion":"other.example.test/v1"`,
		"lowercase":    `"apiversion":"other.example.test/v1"`,
		"numeric":      `"apiVersion":5`,
	}
	for name, field := range fields {
		t.Run(name, func(t *testing.T) {
			front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
				"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
					pageOfItems(w, r, mediaApplication())
				},
				"GET /api/v1/resources/Application/media": applicationRead(mediaApplication()),
				"POST /api/v1/resources/DesktopEntry":     acceptsPin,
			}, nil)
			payload := "{" + field + `,"kind":"DesktopEntry","metadata":{"name":"shortcut-new","namespace":"default"},"spec":{"application":"media","owner":"bob"}}`
			response, body := doWriteRaw(t, front, cookies, http.MethodPost,
				"/api/v1/resources/DesktopEntry?namespace=default", payload)
			if response.StatusCode != http.StatusAccepted {
				t.Fatalf("create = %d %v, want the guarded write accepted", response.StatusCode, body)
			}
			write := onlyWrite(t, fake)
			if !strings.Contains(write.Body, `"owner":"alice"`) || strings.Contains(write.Body, `"owner":"bob"`) {
				t.Fatalf("write body = %s, want the dashboard guard to stamp the session account", write.Body)
			}
		})
	}
}

// TestShortcuts__WriteNeedsTheCSRFToken checks that the session cookie alone
// cannot pin a shortcut (KOSD-C-22).
func TestShortcuts__WriteNeedsTheCSRFToken(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, r *http.Request) {
			pageOfItems(w, r, mediaApplication())
		},
		"GET /api/v1/resources/Application/media": applicationRead(mediaApplication()),
		"POST /api/v1/resources/DesktopEntry":     acceptsPin,
	}, nil)

	request, err := http.NewRequest(http.MethodPost,
		front.URL+"/api/v1/resources/DesktopEntry?apiVersion=desktop.kos.tsic.top/v1&namespace=default",
		strings.NewReader(`{"apiVersion":"desktop.kos.tsic.top/v1","kind":"DesktopEntry","metadata":{"name":"shortcut-new","namespace":"default"},"spec":{"application":"media"}}`))
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("pin without CSRF: %v", err)
	}
	defer response.Body.Close()
	var answer map[string]any
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("pin without CSRF = %d %v, want %d", response.StatusCode, answer, http.StatusForbidden)
	}
	if writes := unsafeWrites(fake); len(writes) != 0 {
		t.Fatalf("entry writes = %+v, want nothing written without the CSRF token", writes)
	}
}

// doWriteWith sends one state-changing request with extra headers.
func doWriteWith(t *testing.T, front *httptest.Server, cookies http.Header, method, path string, body any, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode the request body: %v", err)
		}
		reader = strings.NewReader(string(encoded))
	}
	request, err := http.NewRequest(method, front.URL+path, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	request.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	decoded := map[string]any{}
	_ = json.NewDecoder(response.Body).Decode(&decoded)
	return response, decoded
}

// doWriteRaw sends one state-changing request whose body is already JSON text.
func doWriteRaw(t *testing.T, front *httptest.Server, cookies http.Header, method, path, payload string) (*http.Response, map[string]any) {
	t.Helper()
	request, err := http.NewRequest(method, front.URL+path, strings.NewReader(payload))
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	decoded := map[string]any{}
	_ = json.NewDecoder(response.Body).Decode(&decoded)
	return response, decoded
}
