package backend

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"

	"github.com/tsic404/kosd/pkg/markers"
	"github.com/tsic404/kosd/pkg/reconcile"
	"github.com/tsic404/kosd/pkg/write"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

type stubInventoryRunner struct {
	mu       sync.Mutex
	requests []dock.InventoryRequest
	response dock.InventoryResponse
}

func (r *stubInventoryRunner) Reconcile(context.Context, reconcile.Request) error { return nil }

func (r *stubInventoryRunner) Inventory(_ context.Context, request dock.InventoryRequest) dock.InventoryResponse {
	r.mu.Lock()
	r.requests = append(r.requests, request)
	response := r.response
	r.mu.Unlock()
	if response.RequestID == "" {
		reason := dock.InventoryReasonPending
		response = dock.InventoryResponse{
			RequestID:         request.RequestID,
			InstallationUID:   request.InstallationUID,
			Namespace:         request.Namespace,
			FenceEpoch:        request.WriteFence.Epoch,
			GateState:         dock.InventoryGatePending,
			InventoryRevision: "rev-1",
			ReasonCode:        &reason,
		}
	}
	return response
}

func (r *stubInventoryRunner) Requests() []dock.InventoryRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]dock.InventoryRequest(nil), r.requests...)
}

func inventoryServer(runner *stubInventoryRunner) *Server {
	server := bareServer(runner)
	server.inventory = runner
	server.ready.Store(true)
	return server
}

const validInventoryQuery = `{"requestId":"Q1","installationUID":"install-uid","namespace":"apps","writeFence":{"epoch":"3","state":"closed_drained","previousOpenedEpoch":null}}`

func postInventory(t *testing.T, server *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, dock.InventoryPath, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func TestInventory__AcceptsTheClosedDrainedQuery(t *testing.T) {
	runner := &stubInventoryRunner{}
	server := inventoryServer(runner)
	response := postInventory(t, server, validInventoryQuery)
	if response.Code != http.StatusOK {
		t.Fatalf("inventory answered %d (%s), want 200", response.Code, response.Body.String())
	}
	requests := runner.Requests()
	if len(requests) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(requests))
	}
	got := requests[0]
	if got.RequestID != "Q1" || got.InstallationUID != "install-uid" ||
		got.Namespace != "apps" || got.WriteFence.Epoch != "3" ||
		got.WriteFence.State != dock.InventoryFenceClosedDrained ||
		got.WriteFence.PreviousOpenedEpoch != nil {
		t.Fatalf("decoded request = %+v, want the frozen fields", got)
	}

	var answer map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode inventory answer %q: %v", response.Body.String(), err)
	}
	for _, key := range []string{
		"requestId", "installationUID", "namespace", "fenceEpoch", "gateState",
		"inventoryRevision", "snapshotResourceVersion", "reasonCode", "objects",
	} {
		if _, present := answer[key]; !present {
			t.Fatalf("answer misses required key %q: %s", key, response.Body.String())
		}
	}
	if answer["requestId"] != "Q1" || answer["installationUID"] != "install-uid" ||
		answer["namespace"] != "apps" || answer["fenceEpoch"] != "3" ||
		answer["gateState"] != dock.InventoryGatePending {
		t.Fatalf("answer echo = %v, want the request identity and pending gate", answer)
	}
	if objects, ok := answer["objects"].([]any); !ok || len(objects) != 0 {
		t.Fatalf("answer objects = %#v, want []", answer["objects"])
	}
	if answer["snapshotResourceVersion"] != nil || answer["reasonCode"] != dock.InventoryReasonPending {
		t.Fatalf("answer snapshot/reason = %#v/%#v, want null/inventory_pending",
			answer["snapshotResourceVersion"], answer["reasonCode"])
	}
	if got := response.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("answer Content-Type = %q, want application/json", got)
	}
}

func TestInventory__AcceptsAPreviousOpenedEpochAndCharsetParameter(t *testing.T) {
	runner := &stubInventoryRunner{}
	server := inventoryServer(runner)
	body := strings.Replace(validInventoryQuery, `"previousOpenedEpoch":null`, `"previousOpenedEpoch":"2"`, 1)
	request := httptest.NewRequest(http.MethodPost, dock.InventoryPath, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("inventory answered %d (%s), want 200", response.Code, response.Body.String())
	}
	requests := runner.Requests()
	if len(requests) != 1 || requests[0].WriteFence.PreviousOpenedEpoch == nil ||
		*requests[0].WriteFence.PreviousOpenedEpoch != "2" {
		t.Fatalf("decoded previousOpenedEpoch = %+v, want \"2\"", requests)
	}
}

func TestInventory__RejectsInvalidQueries(t *testing.T) {
	cases := map[string]string{
		"malformed JSON":             `{`,
		"trailing content":           validInventoryQuery + `{}`,
		"array body":                 `[]`,
		"null body":                  `null`,
		"missing requestId":          `{"installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"empty requestId":            `{"requestId":"","installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"blank requestId":            `{"requestId":"  ","installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"null requestId":             `{"requestId":null,"installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"numeric requestId":          `{"requestId":1,"installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"missing installationUID":    `{"requestId":"Q1","namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"null installationUID":       `{"requestId":"Q1","installationUID":null,"namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"missing namespace":          `{"requestId":"Q1","installationUID":"i","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"blank namespace":            `{"requestId":"Q1","installationUID":"i","namespace":" ","writeFence":{"epoch":"1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"missing writeFence":         `{"requestId":"Q1","installationUID":"i","namespace":"apps"}`,
		"null writeFence":            `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":null}`,
		"array writeFence":           `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":[]}`,
		"missing epoch":              `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"state":"closed_drained","previousOpenedEpoch":null}}`,
		"zero epoch":                 `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"0","state":"closed_drained","previousOpenedEpoch":null}}`,
		"leading zero epoch":         `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"01","state":"closed_drained","previousOpenedEpoch":null}}`,
		"negative epoch":             `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"-1","state":"closed_drained","previousOpenedEpoch":null}}`,
		"fractional epoch":           `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"1.5","state":"closed_drained","previousOpenedEpoch":null}}`,
		"numeric epoch":              `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":1,"state":"closed_drained","previousOpenedEpoch":null}}`,
		"null epoch":                 `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":null,"state":"closed_drained","previousOpenedEpoch":null}}`,
		"missing state":              `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","previousOpenedEpoch":null}}`,
		"open state":                 `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"open","previousOpenedEpoch":null}}`,
		"draining state":             `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"closed_draining","previousOpenedEpoch":null}}`,
		"missing previous epoch":     `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"1","state":"closed_drained"}}`,
		"zero previous epoch":        `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"2","state":"closed_drained","previousOpenedEpoch":"0"}}`,
		"numeric previous epoch":     `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"2","state":"closed_drained","previousOpenedEpoch":1}}`,
		"non-numeric previous epoch": `{"requestId":"Q1","installationUID":"i","namespace":"apps","writeFence":{"epoch":"2","state":"closed_drained","previousOpenedEpoch":"one"}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			runner := &stubInventoryRunner{}
			server := inventoryServer(runner)
			response := postInventory(t, server, body)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("invalid query answered %d (%s), want 400", response.Code, response.Body.String())
			}
			if code := failureCode(t, response); code != CodeInventoryInvalid {
				t.Errorf("invalid query code = %q, want %q", code, CodeInventoryInvalid)
			}
			if len(runner.Requests()) != 0 {
				t.Fatalf("invalid query ran %d inventory rounds", len(runner.Requests()))
			}
		})
	}
}

func TestInventory__RequiresJSONContentTypeAndPOST(t *testing.T) {
	runner := &stubInventoryRunner{}
	server := inventoryServer(runner)

	for name, contentType := range map[string]string{"missing": "", "text": "text/plain"} {
		t.Run(name+" content type", func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, dock.InventoryPath, strings.NewReader(validInventoryQuery))
			if contentType != "" {
				request.Header.Set("Content-Type", contentType)
			}
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("Content-Type %q answered %d, want 400", contentType, response.Code)
			}
		})
	}

	t.Run("wrong method", func(t *testing.T) {
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, dock.InventoryPath, nil))
		if response.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET inventory answered %d, want 405", response.Code)
		}
		if code := failureCode(t, response); code != CodeInventoryMethod {
			t.Fatalf("wrong method code = %q, want %q", code, CodeInventoryMethod)
		}
	})

	t.Run("stopping", func(t *testing.T) {
		server := inventoryServer(&stubInventoryRunner{})
		server.stopping.Store(true)
		response := postInventory(t, server, validInventoryQuery)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("stopping inventory answered %d, want 503", response.Code)
		}
		if code := failureCode(t, response); code != CodeInventoryUnavailable {
			t.Fatalf("stopping code = %q, want %q", code, CodeInventoryUnavailable)
		}
	})

	t.Run("no inventory runner", func(t *testing.T) {
		server := bareServer(&roundRecorder{})
		server.ready.Store(true)
		response := postInventory(t, server, validInventoryQuery)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("missing runner answered %d, want 503", response.Code)
		}
	})
}

// statusPatchReactor applies one status-only patch to the fake tracker so the
// assembled controller can write its classification during an inventory round.
func statusPatchReactor(tracker clienttesting.ObjectTracker) clienttesting.ReactionFunc {
	return func(action clienttesting.Action) (bool, runtime.Object, error) {
		patch, ok := action.(clienttesting.PatchAction)
		if !ok || patch.GetPatchType() != types.ApplyPatchType || patch.GetSubresource() != "status" {
			return false, nil, nil
		}
		decoder := json.NewDecoder(bytes.NewReader(patch.GetPatch()))
		decoder.UseNumber()
		document := &unstructured.Unstructured{Object: map[string]any{}}
		if err := decoder.Decode(&document.Object); err != nil {
			return true, nil, err
		}
		convertWholeNumbers(document.Object)
		raw, err := tracker.Get(patch.GetResource(), patch.GetNamespace(), patch.GetName(), metav1.GetOptions{})
		if err != nil {
			return true, nil, err
		}
		current, ok := raw.(*unstructured.Unstructured)
		if !ok {
			return true, nil, nil
		}
		status, found, err := unstructured.NestedMap(document.Object, "status")
		if err != nil {
			return true, nil, err
		}
		if found {
			if err := unstructured.SetNestedMap(current.Object, status, "status"); err != nil {
				return true, nil, err
			}
		} else {
			unstructured.RemoveNestedField(current.Object, "status")
		}
		if err := tracker.Update(patch.GetResource(), current, patch.GetNamespace(), metav1.UpdateOptions{}); err != nil {
			return true, nil, err
		}
		updated, err := tracker.Get(patch.GetResource(), patch.GetNamespace(), patch.GetName(), metav1.GetOptions{})
		return true, updated, err
	}
}

func convertWholeNumbers(object map[string]any) {
	for key, value := range object {
		object[key] = wholeNumberValue(value)
	}
}

func wholeNumberValue(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if whole, err := typed.Int64(); err == nil {
			return whole
		}
		return typed
	case map[string]any:
		convertWholeNumbers(typed)
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = wholeNumberValue(item)
		}
		return typed
	default:
		return value
	}
}

// TestBuildWithClientServesInventory proves the assembled backend routes the
// KOSD-C-128 query through the native entry controller (KOSD-C-128).
func TestBuildWithClientServesInventory(t *testing.T) {
	pki := writeTestPKI(t)
	entry := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": dock.APIGroup + "/" + dock.EntryVersion,
		"kind":       dock.EntryKind,
		"metadata": map[string]any{
			"name": "legacy", "namespace": "apps",
			"uid": "legacy-uid", "resourceVersion": "7",
			"labels": map[string]any{markers.ManagedBy: write.ManagedByValue},
		},
		"spec": map[string]any{"owner": "   "},
	}}
	client := entryClient(entry)
	client.PrependReactor("patch", "*", statusPatchReactor(client.Tracker()))
	server, err := BuildWithClient(ServerConfig{
		TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile,
	}, client, nil)
	if err != nil {
		t.Fatalf("build the backend: %v", err)
	}
	server.ready.Store(true)

	response := postInventory(t, server, validInventoryQuery)
	if response.Code != http.StatusOK {
		t.Fatalf("inventory answered %d (%s), want 200", response.Code, response.Body.String())
	}
	var answer dock.InventoryResponse
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode inventory answer: %v", err)
	}
	if answer.GateState != dock.InventoryGatePassed {
		t.Fatalf("gateState = %q reason %v, want passed", answer.GateState, answer.ReasonCode)
	}
	if answer.SnapshotResourceVersion == nil || *answer.SnapshotResourceVersion == "" {
		t.Fatal("passed answer has no snapshotResourceVersion")
	}
	if len(answer.Objects) != 1 || answer.Objects[0].Name != "legacy" ||
		answer.Objects[0].CleanupState == nil ||
		*answer.Objects[0].CleanupState != dock.CleanupStateLegacyOwnerUnavailable {
		t.Fatalf("inventory objects = %+v, want the classified legacy entry", answer.Objects)
	}
	resource := schema.GroupVersionResource{
		Group: dock.APIGroup, Version: dock.EntryVersion, Resource: dock.EntryResource,
	}
	stored, err := client.Resource(resource).Namespace("apps").Get(context.Background(), "legacy", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the stored legacy entry: %v", err)
	}
	if cleanup, _, _ := unstructured.NestedString(stored.Object, "status", "cleanupState"); cleanup != dock.CleanupStateLegacyOwnerUnavailable {
		t.Fatalf("stored cleanupState = %q, want %s", cleanup, dock.CleanupStateLegacyOwnerUnavailable)
	}
}

func TestServeServesInventoryOverMTLS(t *testing.T) {
	pki := writeTestPKI(t)
	runner := &stubInventoryRunner{}
	server, err := NewServer(ServerConfig{
		TLSCert: pki.serverCert, TLSKey: pki.serverKey, ClientCA: pki.caFile,
	}, runner, nil)
	if err != nil {
		t.Fatalf("build the server: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- server.serve(ctx, listener) }()
	waitReady(t, server)

	base := "https://" + listener.Addr().String()
	client := pki.mtlsClient(t)
	response, err := client.Post(base+dock.InventoryPath, "application/json", strings.NewReader(validInventoryQuery))
	if err != nil {
		t.Fatalf("POST inventory over mTLS: %v", err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("inventory over mTLS = %d, want 200", response.StatusCode)
	}
	if len(runner.Requests()) != 1 {
		t.Fatalf("inventory rounds = %d, want 1", len(runner.Requests()))
	}

	untrusted := newHTTPClient(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pki.caPool(t)})
	if response, err := untrusted.Post(base+dock.InventoryPath, "application/json", strings.NewReader(validInventoryQuery)); err == nil {
		response.Body.Close()
		t.Fatal("the inventory endpoint accepted a peer without a trusted client certificate")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("stop the endpoint: %v", err)
	}
}
