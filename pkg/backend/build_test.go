package backend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/api/v1beta1"
	"github.com/tsic404/kosd/pkg/markers"
	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// entryClient builds the fake dynamic client the native controller reads and
// writes through; the two classes it touches are registered so lists resolve.
func entryClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{
		Group: dock.APIGroup, Version: dock.EntryVersion, Kind: dock.EntryKind,
	}, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{
		Group: dock.APIGroup, Version: dock.EntryVersion, Kind: dock.EntryKind + "List",
	}, &unstructured.UnstructuredList{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{
		Group: api.Group, Version: v1beta1.Version, Kind: dock.ApplicationKind,
	}, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{
		Group: api.Group, Version: v1beta1.Version, Kind: dock.ApplicationKind + "List",
	}, &unstructured.UnstructuredList{})
	listKinds := map[schema.GroupVersionResource]string{
		{Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource}: dock.EntryKind + "List",
		{Group: api.Group, Version: v1beta1.Version, Resource: "applications"}:           dock.ApplicationKind + "List",
	}
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, listKinds, objects...)
}

// TestBuildWithClientRunsTheEntryRound drives one trigger through the assembled
// endpoint with a fake native client: the entry controller removes an entry
// whose application is gone using the declared write scope (KOSD-C-106,
// KOSD-C-109).
func TestBuildWithClientRunsTheEntryRound(t *testing.T) {
	pki := writeTestPKI(t)
	entry := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dock.APIGroup + "/" + dock.EntryVersion,
		"kind":       dock.EntryKind,
		"metadata": map[string]any{
			"name": "desktop", "namespace": "apps",
			"uid": "desktop-uid", "resourceVersion": "7",
			"labels": map[string]any{markers.ManagedBy: write.ManagedByValue},
		},
		"spec": map[string]any{
			"application": "media", "owner": "alice",
			"displayName": "Desktop", "visibility": dock.VisibilityEveryone,
			"applicationRef": map[string]any{
				"group": api.Group, "kind": dock.ApplicationKind, "namespace": "apps",
				"name": "media", "uid": "media-uid", "resourceVersion": "11",
			},
		},
	}}
	client := entryClient(entry)
	server, err := BuildWithClient(ServerConfig{
		TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile,
	}, client, nil)
	if err != nil {
		t.Fatalf("build the backend: %v", err)
	}
	server.ready.Store(true)

	body := triggerJSON(t, ReconcileRequest{
		Group: dock.APIGroup, Resource: dock.EntryResource, Namespace: "apps", Name: "desktop",
	})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/reconcile", strings.NewReader(body)))
	if response.Code != http.StatusNoContent {
		t.Fatalf("reconcile answered %d (%s), want 204", response.Code, response.Body.String())
	}
	resource := schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}
	if _, err := client.Resource(resource).Namespace("apps").Get(context.Background(), "desktop", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("entry read after the round = %v, want NotFound", err)
	}
}

// TestBuildReadsTheClusterIdentity verifies the command wiring reads a named
// kubeconfig or the in-cluster identity and surfaces an unusable configuration
// (KOSD-C-107).
func TestBuildReadsTheClusterIdentity(t *testing.T) {
	pki := writeTestPKI(t)
	cfg := ServerConfig{TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile}
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")

	if _, err := Build(cfg, "", nil); err == nil {
		t.Fatal("Build accepted a missing in-cluster identity")
	}
	if _, err := Build(cfg, filepath.Join(t.TempDir(), "missing"), nil); err == nil {
		t.Fatal("Build accepted a missing kubeconfig")
	}
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	content := `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: test
  context:
    cluster: test
    user: test
current-context: test
users:
- name: test
  user: {}
`
	if err := os.WriteFile(kubeconfig, []byte(content), 0o600); err != nil {
		t.Fatalf("write the kubeconfig: %v", err)
	}
	server, err := Build(cfg, kubeconfig, nil)
	if err != nil {
		t.Fatalf("Build with a kubeconfig: %v", err)
	}
	if server.address != DefaultAddress {
		t.Fatalf("server address = %q, want the default %q", server.address, DefaultAddress)
	}
	if _, err := Build(ServerConfig{}, kubeconfig, nil); err == nil {
		t.Fatal("Build accepted an endpoint with no TLS material")
	}
	if _, err := BuildWithClient(cfg, nil, nil); err == nil {
		t.Fatal("BuildWithClient accepted a nil native client")
	}
}
