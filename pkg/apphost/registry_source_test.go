package apphost_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
)

// mustBase resolves one control-plane base URL for a case that must succeed.
func mustBase(t *testing.T, raw string) *url.URL {
	t.Helper()
	base, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse the base URL: %v", err)
	}
	return base
}

// TestLoadFrom__BuildsTheRegistryFromTheSource checks that reading a source and
// judging it are the same judgement as loading a list by hand: an installed
// application appears and a refused one does not (KOSD-C-73).
func TestLoadFrom__BuildsTheRegistryFromTheSource(t *testing.T) {
	contributions := []apphost.Contribution{
		contributionOf(t, "files-ext", "files", apphost.PhaseReady, manifestDoc(t)),
	}
	registry, err := apphost.LoadFrom(context.Background(), apphost.MemorySource(contributions), apphost.ValidationOptions{})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if apps := registry.Apps(); len(apps) != 1 || apps[0].ID != "files" {
		t.Fatalf("apps = %+v, want the installed application", apps)
	}
	// The source's answers are what the registry serves, so a source reporting an
	// inactive component surfaces nothing.
	inactive, err := apphost.LoadFrom(context.Background(),
		apphost.MemorySource([]apphost.Contribution{
			contributionOf(t, "off-ext", "off", apphost.PhaseDisabled, manifestDoc(t)),
		}), apphost.ValidationOptions{})
	if err != nil {
		t.Fatalf("LoadFrom of an inactive component: %v", err)
	}
	if apps := inactive.Apps(); len(apps) != 0 {
		t.Fatalf("apps of an inactive component = %+v, want none", apps)
	}
}

// failingSource is a source that cannot answer, the way an unreachable control
// plane reads.
type failingSource struct {
	err error
}

func (f failingSource) Contributions(context.Context) ([]apphost.Contribution, error) {
	return nil, f.err
}

// TestLoadFrom__SurfacesASourceThatCannotAnswer checks that a source that cannot
// answer is an error rather than an empty registry, so a read failure is never
// mistaken for "no applications installed" (KOSD-C-73).
func TestLoadFrom__SurfacesASourceThatCannotAnswer(t *testing.T) {
	cause := errors.New("the control plane is unreachable")
	if _, err := apphost.LoadFrom(context.Background(), failingSource{err: cause}, apphost.ValidationOptions{}); !errors.Is(err, cause) {
		t.Fatalf("LoadFrom of a failing source = %v, want %v", err, cause)
	}
}

// TestMemorySource__ReturnsTheHeldContributions checks the in-process source
// returns what the caller holds, so an asset origin or a test can wire it
// directly.
func TestMemorySource__ReturnsTheHeldContributions(t *testing.T) {
	held := []apphost.Contribution{
		contributionOf(t, "files-ext", "files", apphost.PhaseReady, manifestDoc(t)),
	}
	got, err := apphost.MemorySource(held).Contributions(context.Background())
	if err != nil {
		t.Fatalf("MemorySource.Contributions: %v", err)
	}
	// The expectation is built independently of the held slice, so a source
	// that mutates or replaces what it returns fails the comparison.
	want := []apphost.Contribution{
		contributionOf(t, "files-ext", "files", apphost.PhaseReady, manifestDoc(t)),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MemorySource.Contributions = %+v, want the held contributions %+v", got, want)
	}
}

// TestControlPlaneSource__ReadsTheApplicationRegistry checks the control-plane
// read: it fetches the registry path, sends the caller's session, and returns the
// reported contributions (KOSD-C-59, KOSD-C-73).
func TestControlPlaneSource__ReadsTheApplicationRegistry(t *testing.T) {
	var gotAuthorization, gotPath string
	document := manifestDoc(t)
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encode the manifest: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuthorization = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"extension":"files-ext","component":"files",
			"phase":"` + apphost.PhaseReady + `","digest":"sha256:abc","manifest":` + string(raw) + `}]}`))
	}))
	defer server.Close()

	source := &apphost.ControlPlaneSource{BaseURL: mustBase(t, server.URL), Token: "session-token"}

	contributions, err := source.Contributions(context.Background())
	if err != nil {
		t.Fatalf("read the registry: %v", err)
	}
	if gotPath != "/api/v1/apps" || gotAuthorization != "Bearer session-token" {
		t.Fatalf("the read reached %q with %q, want the registry path and the caller session",
			gotPath, gotAuthorization)
	}
	if len(contributions) != 1 || contributions[0].Extension != "files-ext" {
		t.Fatalf("contributions = %+v, want the reported contribution", contributions)
	}
	// The read feeds the registry the same way a hand-built list does.
	registry, err := apphost.LoadFrom(context.Background(), source, apphost.ValidationOptions{})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if apps := registry.Apps(); len(apps) != 1 || apps[0].ID != "files" {
		t.Fatalf("apps = %+v, want the application the control plane reported", apps)
	}
}

// TestControlPlaneSource__RefusesRefusalsAndMalformedAnswers checks the failure
// paths of the read: no upstream configured, a non-2xx answer and a body that is
// not the registry all fail rather than surfacing nothing (KOSD-C-73).
func TestControlPlaneSource__RefusesRefusalsAndMalformedAnswers(t *testing.T) {
	if _, err := (&apphost.ControlPlaneSource{}).Contributions(context.Background()); err == nil {
		t.Fatal("a source with no upstream read, want a refusal")
	}

	unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer unavailable.Close()
	source := &apphost.ControlPlaneSource{BaseURL: mustBase(t, unavailable.URL)}
	if _, err := source.Contributions(context.Background()); err == nil {
		t.Fatal("a non-2xx registry answer was accepted, want a refusal")
	}

	malformed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer malformed.Close()
	if _, err := (&apphost.ControlPlaneSource{BaseURL: mustBase(t, malformed.URL)}).Contributions(context.Background()); err == nil {
		t.Fatal("a body that is not the registry was accepted, want a refusal")
	}
}

// TestLoadFrom__KeepsSameNameApplicationsApartByInstance checks that two
// installed applications with the same display name stay separate by identity:
// both are listed, each resolves by its own id, and removing one contribution
// (an uninstall) leaves the other (DASH-AC-80, DASH-TC-172).
func TestLoadFrom__KeepsSameNameApplicationsApartByInstance(t *testing.T) {
	first := manifestDoc(t)
	first["id"] = "files-a"
	first["icon"] = "https://files-a.apps.example.test/assets/icon.svg"
	first["entry"] = "https://files-a.apps.example.test/index.html"
	second := manifestDoc(t)
	second["id"] = "files-b"
	second["icon"] = "https://files-b.apps.example.test/assets/icon.svg"
	second["entry"] = "https://files-b.apps.example.test/index.html"

	registry, err := apphost.LoadFrom(context.Background(), apphost.MemorySource([]apphost.Contribution{
		contributionOf(t, "files-a-ext", "files-a", apphost.PhaseReady, first),
		contributionOf(t, "files-b-ext", "files-b", apphost.PhaseReady, second),
	}), apphost.ValidationOptions{})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	apps := registry.Apps()
	if len(apps) != 2 || apps[0].ID != "files-a" || apps[1].ID != "files-b" {
		t.Fatalf("apps = %+v, want both same-name instances ordered by identity", apps)
	}
	for _, id := range []string{"files-a", "files-b"} {
		entry, found := registry.App(id)
		if !found || entry.Name != "文件" {
			t.Fatalf("registry.App(%q) = %+v, found=%v; want the instance by its own identity", id, entry, found)
		}
	}

	// Uninstalling one instance removes exactly that one: the other same-name
	// instance is still served.
	after := apphost.Load([]apphost.Contribution{
		contributionOf(t, "files-b-ext", "files-b", apphost.PhaseReady, second),
	}, apphost.ValidationOptions{})
	if apps := after.Apps(); len(apps) != 1 || apps[0].ID != "files-b" {
		t.Fatalf("apps after removing files-a = %+v, want only files-b", apps)
	}
	if _, found := after.App("files-a"); found {
		t.Fatal("the uninstalled instance is still resolvable")
	}
}
