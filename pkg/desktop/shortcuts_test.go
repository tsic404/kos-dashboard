package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"
)

// shortcutCall is one request the shortcut cases' fake control plane received.
type shortcutCall struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   string
}

// shortcutPlane serves the routes a shortcut case declares and records every
// request, so a case can prove both the answer and the write it did or did not
// submit.
func shortcutPlane(t *testing.T, routes map[string]http.HandlerFunc) (*httptest.Server, *[]shortcutCall) {
	t.Helper()
	calls := &[]shortcutCall{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ := io.ReadAll(r.Body)
		*calls = append(*calls, shortcutCall{
			Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), Body: string(payload),
		})
		if handler, found := routes[r.Method+" "+r.URL.Path]; found {
			handler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"missing","stage":"read","retryable":false,"requiresUserAction":false,"sideEffects":"none"}}`))
	}))
	t.Cleanup(server.Close)
	return server, calls
}

// writes keeps the recorded state-changing requests.
func writesOf(calls []shortcutCall) []shortcutCall {
	writes := make([]shortcutCall, 0, len(calls))
	for _, call := range calls {
		if call.Method != http.MethodGet {
			writes = append(writes, call)
		}
	}
	return writes
}

// applicationsAnswered is the read route the fake control plane answers with
// the given visible instances.
func applicationsAnswered(applications []read) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeItems(w, applications)
	}
}

// entriesAnswered is the read route the fake control plane answers with the
// given entries.
func entriesAnswered(entries []read) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeItems(w, entries)
	}
}

// entryAnswered is the single-object read route.
func entryAnswered(entry map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ref":    map[string]any{"kind": "DesktopEntry", "namespace": "default", "name": "shortcut-owned"},
			"object": entry,
		})
	}
}

// answerAccepted is the control-plane write answer KOSD-C-105 describes: an
// acceptance carrying the placeholder's readable reference.
func answerAccepted(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"accepted":true,"ref":{"kind":"DesktopEntry","namespace":"default","name":"shortcut-owned"}}`))
}

// visible is one installed instance the session can see.
func visible(namespace, name string) read {
	return read{
		ref: Ref{Kind: "Application", Namespace: namespace, Name: name}, observedAt: fixedNow.Add(-time.Minute),
		object: applicationObject(namespace, name, map[string]any{"phase": "Ready"}),
	}
}

// entry is one stored desktop entry with the given account as its owner,
// pinned to the fixture instance through a complete UID-backed reference.
func entry(namespace, name, application, owner, displayName string) read {
	spec := map[string]any{
		"application": application, "owner": owner,
		"applicationRef": fixtureApplicationReference(namespace, application),
	}
	if displayName != "" {
		spec["displayName"] = displayName
	}
	return read{
		ref: Ref{Kind: "DesktopEntry", Namespace: namespace, Name: name}, observedAt: fixedNow.Add(-time.Minute),
		object: object(namespace, name, spec, nil),
	}
}

// legacyEntry is one stored entry that carries no application reference, so it
// is never a normal shortcut of the instance it names (DASH-C-30, ADR-059).
func legacyEntry(namespace, name, application, owner string) read {
	return read{
		ref: Ref{Kind: "DesktopEntry", Namespace: namespace, Name: name}, observedAt: fixedNow.Add(-time.Minute),
		object: object(namespace, name, map[string]any{"application": application, "owner": owner}, nil),
	}
}

// oldInstanceEntry is one entry whose complete reference binds an application
// UID that a same-name replacement no longer carries (DASH-C-30).
func oldInstanceEntry(namespace, name, application, owner string) read {
	reference := fixtureApplicationReference(namespace, application)
	reference["uid"] = "uid-" + namespace + "-" + application + "-old"
	return read{
		ref: Ref{Kind: "DesktopEntry", Namespace: namespace, Name: name}, observedAt: fixedNow.Add(-time.Minute),
		object: object(namespace, name, map[string]any{
			"application": application, "owner": owner, "applicationRef": reference,
		}, nil),
	}
}

// TestShortcutRead__ReturnsOnlyTheCallersOwnEntriesForTheInstance checks
// DASH-TC-175's read side: two accounts may both see the instance, but each
// read answers only the caller's own entries, and entries of another instance
// stay out of it (DASH-AC-83, DASH-C-84).
func TestShortcutRead__ReturnsOnlyTheCallersOwnEntriesForTheInstance(t *testing.T) {
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": applicationsAnswered([]read{
			visible("default", "media"), visible("default", "files"),
		}),
		"GET /api/v1/resources/DesktopEntry": entriesAnswered([]read{
			entry("default", "alice-media-b", "media", "alice", "媒体库 B"),
			entry("default", "alice-media-a", "media", "alice", "媒体库 A"),
			entry("default", "bob-media", "media", "bob", "媒体库"),
			entry("default", "legacy-media", "media", "", "旧条目"),
			legacyEntry("default", "alice-legacy", "media", "alice"),
			oldInstanceEntry("default", "alice-old", "media", "alice"),
			entry("default", "alice-files", "files", "alice", "文件"),
		}),
	})

	read, err := newClient(t, server).Own(t.Context(), Instance{Namespace: "default", Application: "media"})
	if err != nil {
		t.Fatalf("read the caller's shortcuts: %v", err)
	}
	if len(read.Items) != 2 {
		t.Fatalf("items = %+v, want only alice's two media entries", read.Items)
	}
	if read.Items[0].ID != "alice-media-a" || read.Items[1].ID != "alice-media-b" {
		t.Fatalf("items = %+v, want both own entries in identity order", read.Items)
	}
	for _, item := range read.Items {
		if item.InstanceRef != "default/media" {
			t.Fatalf("instance reference = %q, want the instance the entry pins", item.InstanceRef)
		}
		if item.DisplayName == "" {
			t.Fatalf("item = %+v, want the entry's display name", item)
		}
	}
	if read.ObservedAt.IsZero() {
		t.Fatal("the answer carries no observation time")
	}

	bobRead, err := newClientAs(t, server, "bob").Own(t.Context(), Instance{Namespace: "default", Application: "media"})
	if err != nil {
		t.Fatalf("read bob's shortcuts: %v", err)
	}
	if len(bobRead.Items) != 1 || bobRead.Items[0].ID != "bob-media" {
		t.Fatalf("bob items = %+v, want only bob's own entry", bobRead.Items)
	}

	filesRead, err := newClient(t, server).Own(t.Context(), Instance{Namespace: "default", Application: "files"})
	if err != nil {
		t.Fatalf("read alice's file shortcuts: %v", err)
	}
	if len(filesRead.Items) != 1 || filesRead.Items[0].InstanceRef != "default/files" {
		t.Fatalf("files items = %+v, want another instance's entries left out", filesRead.Items)
	}
}

// TestShortcutRead__AnswersAnEmptyCollectionWhenTheAccountOwnsNoEntry checks
// that "no own entry" is an empty collection, not a failure (DASH-AC-83).
func TestShortcutRead__AnswersAnEmptyCollectionWhenTheAccountOwnsNoEntry(t *testing.T) {
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": applicationsAnswered([]read{visible("default", "media")}),
		"GET /api/v1/resources/DesktopEntry": entriesAnswered([]read{
			entry("default", "alice-media", "media", "alice", "媒体库"),
		}),
	})

	read, err := newClientAs(t, server, "carol").Own(t.Context(), Instance{Namespace: "default", Application: "media"})
	if err != nil {
		t.Fatalf("read carol's shortcuts: %v", err)
	}
	if read.Items == nil || len(read.Items) != 0 {
		t.Fatalf("items = %v, want an empty collection", read.Items)
	}
	if read.ObservedAt.IsZero() {
		t.Fatal("an empty answer carries no observation time")
	}
}

// TestShortcutRead__WithholdsTheEntriesOfAnInvisibleInstance checks that an
// instance the session cannot see discloses no entry at all (DASH-AC-83).
func TestShortcutRead__WithholdsTheEntriesOfAnInvisibleInstance(t *testing.T) {
	server, calls := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": applicationsAnswered([]read{visible("default", "files")}),
		"GET /api/v1/resources/DesktopEntry": entriesAnswered([]read{
			entry("default", "alice-secret", "secret", "alice", "秘密"),
		}),
	})

	read, err := newClient(t, server).Own(t.Context(), Instance{Namespace: "default", Application: "secret"})
	if err != nil {
		t.Fatalf("read an invisible instance: %v", err)
	}
	if len(read.Items) != 0 {
		t.Fatalf("items = %+v, want no disclosure for an invisible instance", read.Items)
	}
	for _, call := range *calls {
		if call.Path == "/api/v1/resources/DesktopEntry" {
			t.Fatal("the read listed entries before proving the instance visible")
		}
	}
}

// TestShortcutRead__ReportsASourceFailureInsteadOfAnEmptyCollection checks that
// an unreadable entry source is a failure with the control plane's envelope,
// never the empty collection that means "no own entry" (DASH-AC-83).
func TestShortcutRead__ReportsASourceFailureInsteadOfAnEmptyCollection(t *testing.T) {
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": applicationsAnswered([]read{visible("default", "media")}),
		"GET /api/v1/resources/DesktopEntry": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"database_unavailable","message":"控制面数据库暂不可用，请稍后重试","stage":"read","retryable":true,"requiresUserAction":false,"sideEffects":"none"}}`))
		},
	})

	_, err := newClient(t, server).Own(t.Context(), Instance{Namespace: "default", Application: "media"})
	failure, ok := err.(*Failure)
	if !ok {
		t.Fatalf("read error = %v, want a control-plane failure", err)
	}
	if failure.Status != http.StatusServiceUnavailable {
		t.Fatalf("failure status = %d, want the source's refusal", failure.Status)
	}
	envelope := map[string]any{}
	if err := json.Unmarshal(failure.Body, &envelope); err != nil {
		t.Fatalf("decode the refusal: %v", err)
	}
	if code, _ := envelope["error"].(map[string]any)["code"].(string); code != "database_unavailable" {
		t.Fatalf("refusal = %v, want the source's own code", envelope)
	}
}

// TestPinShortcut__WritesTheEntryOwnedByTheSessionAccount checks DASH-TC-173's
// write side: the front names the instance, and the entry's owner is the
// session account, never a value the request supplies (DASH-AC-81, DASH-C-82).
// TestShortcutTarget__ReportsVisibilityForAPin checks the judgement a pin
// needs: the instance is visible to the session, and an instance missing from
// the projection is not (DASH-AC-81, DASH-C-82).
func TestShortcutTarget__ReportsVisibilityForAPin(t *testing.T) {
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": applicationsAnswered([]read{visible("default", "media")}),
	})

	client := newClient(t, server)
	seen, err := client.Visible(t.Context(), Instance{Namespace: "default", Application: "media"})
	if err != nil || !seen {
		t.Fatalf("visible = %v, err = %v, want the installed instance to be seen", seen, err)
	}
	seen, err = client.Visible(t.Context(), Instance{Namespace: "default", Application: "secret"})
	if err != nil || seen {
		t.Fatalf("visible = %v, err = %v, want an unlisted instance not to be seen", seen, err)
	}
}

// TestShortcutEntry__AnswersTheOwnersAccountAndVersion checks the two facts a
// write is bound to: the entry names its owning account, and it carries the
// version the control plane requires the write to match (DASH-C-82, KOSD-C-12).
func TestShortcutEntry__AnswersTheOwnersAccountAndVersion(t *testing.T) {
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/DesktopEntry/shortcut-alice": entryAnswered(map[string]any{
			"metadata": map[string]any{"name": "shortcut-alice", "namespace": "default", "resourceVersion": "7"},
			"spec":     map[string]any{"application": "media", "owner": "alice"},
		}),
	})

	entry, err := newClient(t, server).EntryOf(t.Context(), "default", "shortcut-alice")
	if err != nil || entry.Owner != "alice" || entry.Version != "7" {
		t.Fatalf("entry = %+v, err = %v, want the owning account and the stored version", entry, err)
	}
	if _, err := newClient(t, server).EntryOf(t.Context(), "default", "shortcut-missing"); err != ErrShortcutUnknown {
		t.Fatalf("missing entry error = %v, want a missing shortcut", err)
	}
}

func TestApplicationOf__ReturnsTheAuthoritativeIdentityAndVersion(t *testing.T) {
	server, calls := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application/media": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ref":        map[string]any{"kind": "Application", "namespace": "default", "name": "media"},
				"observedAt": fixedNow.Add(-time.Minute),
				"object": map[string]any{
					"metadata": map[string]any{
						"name": "media", "namespace": "default",
						"uid": "media-uid", "resourceVersion": "11",
					},
				},
			})
		},
	})

	target, err := newClient(t, server).ApplicationOf(t.Context(), Instance{Namespace: "default", Application: "media"})
	if err != nil {
		t.Fatalf("read the application target: %v", err)
	}
	want := ApplicationTarget{Namespace: "default", Name: "media", UID: "media-uid", ResourceVersion: "11"}
	if target != want {
		t.Fatalf("target = %+v, want %+v", target, want)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %+v, want one authoritative read", *calls)
	}
	call := (*calls)[0]
	if call.Path != "/api/v1/resources/Application/media" || call.Query.Get("namespace") != "default" ||
		call.Query.Get("apiVersion") != "kos.tsic.top/v1beta1" {
		t.Fatalf("read = %+v, want the visible Application in the entry's namespace", call)
	}
}

func TestApplicationOf__AnswersAnInvisibleInstanceAsInvisible(t *testing.T) {
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application/secret": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"missing","stage":"read","retryable":false,"requiresUserAction":false,"sideEffects":"none"}}`))
		},
	})

	_, err := newClient(t, server).ApplicationOf(t.Context(), Instance{Namespace: "default", Application: "secret"})
	if !errors.Is(err, ErrInstanceInvisible) {
		t.Fatalf("invisible application error = %v, want %v", err, ErrInstanceInvisible)
	}
}

func TestApplicationOf__RefusesAnIncompleteAuthoritativeBasis(t *testing.T) {
	cases := []struct {
		name      string
		namespace string
		uid       string
		version   string
	}{
		{name: "missing uid", namespace: "default", version: "11"},
		{name: "missing version", namespace: "default", uid: "media-uid"},
		{name: "wrong namespace", namespace: "other", uid: "media-uid", version: "11"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
				"GET /api/v1/resources/Application/media": func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ref":        map[string]any{"kind": "Application", "namespace": "default", "name": "media"},
						"observedAt": fixedNow.Add(-time.Minute),
						"object": map[string]any{
							"metadata": map[string]any{
								"name": "media", "namespace": testCase.namespace,
								"uid": testCase.uid, "resourceVersion": testCase.version,
							},
						},
					})
				},
			})

			_, err := newClient(t, server).ApplicationOf(t.Context(), Instance{Namespace: "default", Application: "media"})
			failure, ok := err.(*Failure)
			if !ok || failure.Status != http.StatusBadGateway {
				t.Fatalf("incomplete basis error = %v, want a 502 failure", err)
			}
		})
	}
}

func TestShortcutEntry__KeepsTheStoredApplicationReference(t *testing.T) {
	stored := map[string]any{
		"group": "kos.tsic.top", "kind": "Application", "namespace": "default",
		"name": "media", "uid": "media-uid", "resourceVersion": "11",
	}
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/DesktopEntry/shortcut-alice": entryAnswered(map[string]any{
			"metadata": map[string]any{"name": "shortcut-alice", "namespace": "default", "resourceVersion": "7"},
			"spec": map[string]any{
				"application": "media", "owner": "alice",
				"applicationRef": stored,
			},
		}),
		"GET /api/v1/resources/DesktopEntry/shortcut-legacy": entryAnswered(map[string]any{
			"metadata": map[string]any{"name": "shortcut-legacy", "namespace": "default", "resourceVersion": "8"},
			"spec":     map[string]any{"application": "media", "owner": "alice"},
		}),
	})

	context := t.Context()
	entry, err := newClient(t, server).EntryOf(context, "default", "shortcut-alice")
	if err != nil {
		t.Fatalf("read the stored entry: %v", err)
	}
	if entry.Application != "media" || !reflect.DeepEqual(entry.ApplicationRef, stored) {
		t.Fatalf("entry = %+v, want the stored application and complete reference", entry)
	}
	legacy, err := newClient(t, server).EntryOf(context, "default", "shortcut-legacy")
	if err != nil {
		t.Fatalf("read the legacy entry: %v", err)
	}
	if legacy.Application != "media" || legacy.ApplicationRef != nil {
		t.Fatalf("legacy entry = %+v, want no application reference", legacy)
	}
}

func TestDesktopPage__HidesAnotherAccountsShortcut(t *testing.T) {
	server, _ := shortcutPlane(t, map[string]http.HandlerFunc{
		"GET /api/v1/resources/Application": applicationsAnswered([]read{visible("default", "media")}),
		"GET /api/v1/resources/DesktopEntry": entriesAnswered([]read{
			entry("default", "alice-media", "media", "alice", "媒体库"),
			entry("default", "bob-media", "media", "bob", "媒体库"),
		}),
		"GET /api/v1/resources/Endpoint":        entriesAnswered(nil),
		"GET /api/v1/preferences/kos-dashboard": preferencesRead(nil),
		"GET /api/v1/events": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"observedAt": fixedNow.Add(-time.Minute), "window": "1h", "events": []map[string]any{},
			})
		},
	})

	page, err := newClient(t, server).Page(context.Background())
	if err != nil {
		t.Fatalf("read the desktop page: %v", err)
	}
	rendered := entriesOf(t, itemOf(t, page, ItemEntries))
	if len(rendered) != 1 || rendered[0].Name != "alice-media" {
		t.Fatalf("entries = %+v, want only the caller's own shortcut", rendered)
	}
}
