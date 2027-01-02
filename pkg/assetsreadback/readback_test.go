package assetsreadback

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const testNamespace = "kos-system"

var testClock = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            AssetTLSSecretName,
			Namespace:       testNamespace,
			UID:             "secret-uid",
			ResourceVersion: "42",
			Annotations: map[string]string{
				AssetCertVersionAnnotation: "cert-v1",
				AssetCAVersionAnnotation:   "ca-v1",
				InstallationUIDAnnotation:  "install-uid",
			},
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{
			"tls.crt": []byte("CERTIFICATE-DATA"),
			"tls.key": []byte("PRIVATE-KEY-DATA"),
			"ca.crt":  []byte("CA-DATA"),
		},
	}
}

func testService() *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      AssetServiceName,
			Namespace: testNamespace,
			UID:       "service-uid",
		},
		Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "kos-dashboard"}},
	}
}

func testEndpointSlice(name string, endpoints ...discoveryv1.Endpoint) *discoveryv1.EndpointSlice {
	return &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
			Labels:    map[string]string{discoveryv1.LabelServiceName: AssetServiceName},
			OwnerReferences: []metav1.OwnerReference{{
				Kind: "Service",
				Name: AssetServiceName,
				UID:  "service-uid",
			}},
		},
		Endpoints: endpoints,
	}
}

func readyEndpoint(name string, uid types.UID) discoveryv1.Endpoint {
	ready := true
	terminating := false
	return discoveryv1.Endpoint{
		Conditions: discoveryv1.EndpointConditions{Ready: &ready, Terminating: &terminating},
		TargetRef: &corev1.ObjectReference{
			Kind:      "Pod",
			Namespace: testNamespace,
			Name:      name,
			UID:       uid,
		},
	}
}

func testPod(name string, uid types.UID) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
			UID:       uid,
			Labels:    map[string]string{"app": "kos-dashboard"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: BFFContainerName,
				VolumeMounts: []corev1.VolumeMount{{
					Name:      "assets-tls",
					MountPath: "/run/kos-dashboard/assets-tls",
					ReadOnly:  true,
				}},
			}},
			Volumes: []corev1.Volume{{
				Name: "assets-tls",
				VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
					SecretName: AssetTLSSecretName,
					Items: []corev1.KeyToPath{
						{Key: "tls.crt", Path: "tls.crt"},
						{Key: "tls.key", Path: "tls.key"},
						{Key: "ca.crt", Path: "ca.crt"},
					},
				}},
			}},
		},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
			Type:   corev1.PodReady,
			Status: corev1.ConditionTrue,
		}}},
	}
}

func newFixture() *fake.Clientset {
	return fake.NewSimpleClientset(
		testSecret(),
		testService(),
		testEndpointSlice("assets-abc", readyEndpoint("bff-a", "pod-uid-a")),
		testPod("bff-a", "pod-uid-a"),
	)
}

func newTestReconciler(t *testing.T, client *fake.Clientset) *Reconciler {
	t.Helper()
	reconciler, err := New(Config{
		Client:    client,
		Namespace: testNamespace,
		Now:       func() time.Time { return testClock },
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return reconciler
}

func readReadback(t *testing.T, client *fake.Clientset) (map[string]any, string) {
	t.Helper()
	configMap, err := client.CoreV1().ConfigMaps(testNamespace).Get(context.Background(), AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("readback ConfigMap missing: %v", err)
	}
	if len(configMap.Data) != 1 {
		t.Fatalf("readback ConfigMap data keys = %v, want only %s", configMap.Data, AssetReadbackKey)
	}
	encoded, ok := configMap.Data[AssetReadbackKey]
	if !ok {
		t.Fatalf("readback ConfigMap data keys = %v, want %s", configMap.Data, AssetReadbackKey)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(encoded), &document); err != nil {
		t.Fatalf("readback.json is not valid JSON: %v", err)
	}
	return document, encoded
}

func assertNoReadback(t *testing.T, client *fake.Clientset) {
	t.Helper()
	_, err := client.CoreV1().ConfigMaps(testNamespace).Get(context.Background(), AssetReadbackConfigMap, metav1.GetOptions{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("readback ConfigMap error = %v, want NotFound", err)
	}
}

func TestReconcileWritesReadbackWhenAllReadyPodsProveCurrentSecret(t *testing.T) {
	client := newFixture()
	client.Tracker().Add(testEndpointSlice("assets-def", readyEndpoint("bff-b", "pod-uid-b")))
	client.Tracker().Add(testPod("bff-b", "pod-uid-b"))
	unready := false
	unreadyEndpoint := readyEndpoint("bff-c", "pod-uid-c")
	unreadyEndpoint.Conditions.Ready = &unready
	client.Tracker().Add(testEndpointSlice("assets-unready", unreadyEndpoint))
	foreign := testEndpointSlice("assets-foreign", readyEndpoint("not-ready-pod", "pod-uid-c"))
	foreign.OwnerReferences[0].UID = "other-service"
	client.Tracker().Add(foreign)

	if err := newTestReconciler(t, client).Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}

	document, encoded := readReadback(t, client)
	if document["schemaVersion"] != float64(ReadbackSchemaVersion) {
		t.Fatalf("schemaVersion = %v, want %d", document["schemaVersion"], ReadbackSchemaVersion)
	}
	if document["generatedAt"] != testClock.Format(time.RFC3339) {
		t.Fatalf("generatedAt = %v, want %s", document["generatedAt"], testClock.Format(time.RFC3339))
	}
	secret, ok := document["secret"].(map[string]any)
	if !ok {
		t.Fatalf("secret = %T, want object", document["secret"])
	}
	if secret["uid"] != "secret-uid" || secret["resourceVersion"] != "42" ||
		secret["asset-cert-version"] != "cert-v1" || secret["asset-ca-version"] != "ca-v1" {
		t.Fatalf("secret = %v", secret)
	}
	if len(secret) != 4 {
		t.Fatalf("secret has keys %v, want exactly uid, resourceVersion and two asset versions", secret)
	}
	pods, ok := document["bffPods"].([]any)
	if !ok || len(pods) != 2 {
		t.Fatalf("bffPods = %v, want 2 entries", document["bffPods"])
	}
	first, _ := pods[0].(map[string]any)
	second, _ := pods[1].(map[string]any)
	if first["uid"] != "pod-uid-a" || second["uid"] != "pod-uid-b" {
		t.Fatalf("bffPods order = %v, %v; want sorted by uid", first["uid"], second["uid"])
	}
	for _, entry := range []map[string]any{first, second} {
		if entry["container"] != BFFContainerName || entry["mountPath"] != AssetTLSMountPath {
			t.Fatalf("bffPod = %v", entry)
		}
		filenames, _ := entry["filenames"].([]any)
		if len(filenames) != 3 || filenames[0] != "tls.crt" || filenames[1] != "tls.key" || filenames[2] != "ca.crt" {
			t.Fatalf("bffPod filenames = %v, want tls.crt, tls.key, ca.crt", entry["filenames"])
		}
	}
	for _, material := range []string{"CERTIFICATE-DATA", "PRIVATE-KEY-DATA", "CA-DATA", "BEGIN CERTIFICATE", "BEGIN PRIVATE KEY"} {
		if strings.Contains(encoded, material) {
			t.Fatalf("readback.json contains certificate or key material %q", material)
		}
	}
}

func TestReconcileAcceptsProjectedFilenamesWithoutExplicitItems(t *testing.T) {
	client := newFixture()
	pod := testPod("bff-a", "pod-uid-a")
	pod.Spec.Volumes[0].Secret.Items = nil
	if err := client.Tracker().Update(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, pod, testNamespace); err != nil {
		t.Fatalf("update pod: %v", err)
	}
	if err := newTestReconciler(t, client).Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	readReadback(t, client)
}

func TestReconcileDoesNotWriteWhenProofIsIncomplete(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*fake.Clientset)
	}{
		{
			name: "no EndpointSlices",
			mutate: func(c *fake.Clientset) {
				if err := c.Tracker().Delete(schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}, testNamespace, "assets-abc"); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "EndpointSlice belongs to another Service UID",
			mutate: func(c *fake.Clientset) {
				slice := testEndpointSlice("assets-abc", readyEndpoint("bff-a", "pod-uid-a"))
				slice.OwnerReferences[0].UID = "other-service"
				replaceSlice(t, c, slice)
			},
		},
		{
			name: "EndpointSlice lacks Service name label",
			mutate: func(c *fake.Clientset) {
				slice := testEndpointSlice("assets-abc", readyEndpoint("bff-a", "pod-uid-a"))
				slice.Labels = nil
				replaceSlice(t, c, slice)
			},
		},
		{
			name: "endpoint is not ready",
			mutate: func(c *fake.Clientset) {
				ready := false
				slice := testEndpointSlice("assets-abc", readyEndpoint("bff-a", "pod-uid-a"))
				slice.Endpoints[0].Conditions.Ready = &ready
				replaceSlice(t, c, slice)
			},
		},
		{
			name: "endpoint is terminating",
			mutate: func(c *fake.Clientset) {
				terminating := true
				slice := testEndpointSlice("assets-abc", readyEndpoint("bff-a", "pod-uid-a"))
				slice.Endpoints[0].Conditions.Terminating = &terminating
				replaceSlice(t, c, slice)
			},
		},
		{
			name: "ready endpoint has incomplete targetRef",
			mutate: func(c *fake.Clientset) {
				slice := testEndpointSlice("assets-abc", readyEndpoint("bff-a", "pod-uid-a"))
				slice.Endpoints[0].TargetRef.UID = ""
				replaceSlice(t, c, slice)
			},
		},
		{
			name: "ready endpoint targets another namespace",
			mutate: func(c *fake.Clientset) {
				slice := testEndpointSlice("assets-abc", readyEndpoint("bff-a", "pod-uid-a"))
				slice.Endpoints[0].TargetRef.Namespace = "other"
				replaceSlice(t, c, slice)
			},
		},
		{
			name: "service has no selector",
			mutate: func(c *fake.Clientset) {
				service := testService()
				service.Spec.Selector = nil
				replaceService(t, c, service)
			},
		},
		{
			name: "secret missing",
			mutate: func(c *fake.Clientset) {
				if err := c.Tracker().Delete(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, testNamespace, AssetTLSSecretName); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "secret wrong type",
			mutate: func(c *fake.Clientset) {
				secret := testSecret()
				secret.Type = corev1.SecretTypeOpaque
				replaceSecret(t, c, secret)
			},
		},
		{
			name: "secret missing file",
			mutate: func(c *fake.Clientset) {
				secret := testSecret()
				delete(secret.Data, "ca.crt")
				replaceSecret(t, c, secret)
			},
		},
		{
			name: "secret extra file",
			mutate: func(c *fake.Clientset) {
				secret := testSecret()
				secret.Data["extra"] = []byte("x")
				replaceSecret(t, c, secret)
			},
		},
		{
			name: "secret empty file",
			mutate: func(c *fake.Clientset) {
				secret := testSecret()
				secret.Data["tls.key"] = nil
				replaceSecret(t, c, secret)
			},
		},
		{
			name: "secret missing cert version annotation",
			mutate: func(c *fake.Clientset) {
				secret := testSecret()
				delete(secret.Annotations, AssetCertVersionAnnotation)
				replaceSecret(t, c, secret)
			},
		},
		{
			name: "secret missing CA version annotation",
			mutate: func(c *fake.Clientset) {
				secret := testSecret()
				delete(secret.Annotations, AssetCAVersionAnnotation)
				replaceSecret(t, c, secret)
			},
		},
		{
			name: "secret missing installation annotation",
			mutate: func(c *fake.Clientset) {
				secret := testSecret()
				delete(secret.Annotations, InstallationUIDAnnotation)
				replaceSecret(t, c, secret)
			},
		},
		{
			name: "pod missing",
			mutate: func(c *fake.Clientset) {
				if err := c.Tracker().Delete(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, testNamespace, "bff-a"); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "pod UID differs from targetRef",
			mutate: func(c *fake.Clientset) {
				replacePod(t, c, testPod("bff-a", "other-uid"))
			},
		},
		{
			name: "pod not ready",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Status.Conditions[0].Status = corev1.ConditionFalse
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod ready condition absent",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Status.Conditions = nil
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod deleting",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				now := metav1.Now()
				pod.DeletionTimestamp = &now
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod no longer selected by Service",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Labels = map[string]string{"app": "other"}
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod lacks BFF container",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers[0].Name = "other"
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod has duplicate BFF container",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers = append(pod.Spec.Containers, *pod.Spec.Containers[0].DeepCopy())
				replacePod(t, c, pod)
			},
		},
		{
			name: "BFF container does not mount asset volume",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers[0].VolumeMounts[0].Name = "other"
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume mounted at wrong path",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers[0].VolumeMounts[0].MountPath = "/run/other"
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume mounted writable",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers[0].VolumeMounts[0].ReadOnly = false
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume mounted through subPath",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers[0].VolumeMounts[0].SubPath = "tls"
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume mounted through subPathExpr",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers[0].VolumeMounts[0].SubPathExpr = "$(POD_NAME)"
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume mounted twice",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, pod.Spec.Containers[0].VolumeMounts[0])
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod has no asset secret volume",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes = nil
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod projects another Secret",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes[0].Secret.SecretName = "other-secret"
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod projects asset Secret through projected volume",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes[0].VolumeSource = corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: AssetTLSSecretName}}}}}}
				replacePod(t, c, pod)
			},
		},
		{
			name: "pod has two volumes referencing asset Secret",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				extra := pod.Spec.Volumes[0].DeepCopy()
				extra.Name = "assets-tls-extra"
				pod.Spec.Volumes = append(pod.Spec.Volumes, *extra)
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume projects extra file",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes[0].Secret.Items = append(pod.Spec.Volumes[0].Secret.Items, corev1.KeyToPath{Key: "extra", Path: "extra"})
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume drops file",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes[0].Secret.Items = pod.Spec.Volumes[0].Secret.Items[:2]
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume renames file",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes[0].Secret.Items[0].Path = "server.crt"
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume projects unknown key",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes[0].Secret.Items[0].Key = "other"
				pod.Spec.Volumes[0].Secret.Items[0].Path = "other"
				replacePod(t, c, pod)
			},
		},
		{
			name: "asset volume duplicates file item",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Volumes[0].Secret.Items[1] = pod.Spec.Volumes[0].Secret.Items[0]
				replacePod(t, c, pod)
			},
		},
		{
			name: "sidecar can read asset volume",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "sidecar", VolumeMounts: pod.Spec.Containers[0].VolumeMounts})
				replacePod(t, c, pod)
			},
		},
		{
			name: "init container can read asset volume",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.InitContainers = []corev1.Container{{Name: "init", VolumeMounts: pod.Spec.Containers[0].VolumeMounts}}
				replacePod(t, c, pod)
			},
		},
		{
			name: "ephemeral container can read asset volume",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.EphemeralContainers = []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug", VolumeMounts: pod.Spec.Containers[0].VolumeMounts}}}
				replacePod(t, c, pod)
			},
		},
		{
			name: "sidecar reads asset Secret through envFrom",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "sidecar", EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: AssetTLSSecretName}}}}})
				replacePod(t, c, pod)
			},
		},
		{
			name: "sidecar reads asset Secret through env",
			mutate: func(c *fake.Clientset) {
				pod := testPod("bff-a", "pod-uid-a")
				pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "sidecar", Env: []corev1.EnvVar{{Name: "KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: AssetTLSSecretName}, Key: "tls.key"}}}}})
				replacePod(t, c, pod)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := newFixture()
			tc.mutate(client)
			if err := newTestReconciler(t, client).Reconcile(context.Background()); err == nil {
				t.Fatal("Reconcile() error = nil, want proof failure")
			}
			assertNoReadback(t, client)
		})
	}
}

func TestReconcileRejectsConflictingPodNamesForOneUID(t *testing.T) {
	client := newFixture()
	client.Tracker().Add(testEndpointSlice("assets-conflict", readyEndpoint("bff-duplicate", "pod-uid-a")))
	if err := newTestReconciler(t, client).Reconcile(context.Background()); err == nil {
		t.Fatal("Reconcile() error = nil, want conflicting targetRef error")
	}
	assertNoReadback(t, client)
}

func TestReconcileLeavesPreviousReadbackUntouchedWhenProofFails(t *testing.T) {
	client := newFixture()
	stale := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: AssetReadbackConfigMap, Namespace: testNamespace, ResourceVersion: "7"},
		Data:       map[string]string{AssetReadbackKey: `{"schemaVersion":1,"secret":{"uid":"old"}}`},
	}
	client.Tracker().Add(stale)
	pod := testPod("bff-a", "pod-uid-a")
	pod.Status.Conditions[0].Status = corev1.ConditionFalse
	replacePod(t, client, pod)

	if err := newTestReconciler(t, client).Reconcile(context.Background()); err == nil {
		t.Fatal("Reconcile() error = nil, want proof failure")
	}

	current, err := client.CoreV1().ConfigMaps(testNamespace).Get(context.Background(), AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get readback: %v", err)
	}
	if current.Data[AssetReadbackKey] != stale.Data[AssetReadbackKey] || current.ResourceVersion != "7" {
		t.Fatalf("readback changed while proof failed: %#v", current)
	}
}

func TestReconcileUpdatesReadbackAfterRotation(t *testing.T) {
	client := newFixture()
	old := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: AssetReadbackConfigMap, Namespace: testNamespace, ResourceVersion: "7"},
		Data:       map[string]string{AssetReadbackKey: `{"schemaVersion":1,"secret":{"uid":"secret-uid","resourceVersion":"42","asset-cert-version":"cert-v1","asset-ca-version":"ca-v1"},"bffPods":[{"uid":"pod-uid-a","container":"kos-dashboard","mountPath":"/run/kos-dashboard/assets-tls/","filenames":["tls.crt","tls.key","ca.crt"]}],"generatedAt":"2026-01-01T00:00:00Z"}`},
	}
	client.Tracker().Add(old)
	rotated := testSecret()
	rotated.ResourceVersion = "43"
	rotated.Annotations[AssetCertVersionAnnotation] = "cert-v2"
	rotated.Annotations[AssetCAVersionAnnotation] = "ca-v2"
	rotated.Data["tls.crt"] = []byte("NEW-CERTIFICATE-DATA")
	replaceSecret(t, client, rotated)
	if err := client.Tracker().Add(testPod("bff-b", "pod-uid-b")); err != nil {
		t.Fatal(err)
	}
	replaceSlice(t, client, testEndpointSlice("assets-abc", readyEndpoint("bff-b", "pod-uid-b")))
	if err := client.Tracker().Delete(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, testNamespace, "bff-a"); err != nil {
		t.Fatal(err)
	}

	later := testClock.Add(time.Minute)
	reconciler, err := New(Config{Client: client, Namespace: testNamespace, Now: func() time.Time { return later }})
	if err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	document, _ := readReadback(t, client)
	secret := document["secret"].(map[string]any)
	if secret["resourceVersion"] != "43" || secret["asset-cert-version"] != "cert-v2" || secret["asset-ca-version"] != "ca-v2" {
		t.Fatalf("secret = %v, want rotated version", secret)
	}
	pods := document["bffPods"].([]any)
	if len(pods) != 1 || pods[0].(map[string]any)["uid"] != "pod-uid-b" {
		t.Fatalf("bffPods = %v, want rotated Pod", pods)
	}
	if document["generatedAt"] != later.Format(time.RFC3339) {
		t.Fatalf("generatedAt = %v, want %s", document["generatedAt"], later.Format(time.RFC3339))
	}
	current, _ := client.CoreV1().ConfigMaps(testNamespace).Get(context.Background(), AssetReadbackConfigMap, metav1.GetOptions{})
	if current.ResourceVersion != "7" {
		t.Fatalf("resourceVersion = %q, want conditional update against fetched 7", current.ResourceVersion)
	}
}

func TestReconcileKeepsReadbackStableWhenDocumentIsUnchanged(t *testing.T) {
	client := newFixture()
	initial := newTestReconciler(t, client)
	if err := initial.Reconcile(context.Background()); err != nil {
		t.Fatalf("first Reconcile() error = %v", err)
	}
	_, first := readReadback(t, client)
	updates := 0
	client.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		updates++
		return false, nil, nil
	})
	later, err := New(Config{Client: client, Namespace: testNamespace, Now: func() time.Time { return testClock.Add(time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := later.Reconcile(context.Background()); err != nil {
		t.Fatalf("second Reconcile() error = %v", err)
	}
	_, second := readReadback(t, client)
	if updates != 0 || first != second {
		t.Fatalf("unchanged readback updated %d times; first=%s second=%s", updates, first, second)
	}
}

func TestReconcileReplacesStaleReadbackShape(t *testing.T) {
	client := newFixture()
	stale := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: AssetReadbackConfigMap, Namespace: testNamespace, ResourceVersion: "9"},
		Data:       map[string]string{AssetReadbackKey: "not-json", "other": "value"},
	}
	client.Tracker().Add(stale)
	if err := newTestReconciler(t, client).Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	document, _ := readReadback(t, client)
	if document["schemaVersion"] != float64(ReadbackSchemaVersion) {
		t.Fatalf("schemaVersion = %v", document["schemaVersion"])
	}
}

func TestReconcileReplacesReadbackCarryingUnknownFieldsAndKeyMaterial(t *testing.T) {
	client := newFixture()
	reconciler := newTestReconciler(t, client)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("first Reconcile() error = %v", err)
	}
	_, baseline := readReadback(t, client)
	var tampered map[string]any
	if err := json.Unmarshal([]byte(baseline), &tampered); err != nil {
		t.Fatalf("decode baseline readback: %v", err)
	}
	tampered["tls.crt"] = "-----BEGIN CERTIFICATE-----CERTIFICATE-DATA-----END CERTIFICATE-----"
	tampered["tls.key"] = "-----BEGIN PRIVATE KEY-----PRIVATE-KEY-DATA-----END PRIVATE KEY-----"
	secret, ok := tampered["secret"].(map[string]any)
	if !ok {
		t.Fatalf("baseline secret = %T, want object", tampered["secret"])
	}
	secret["privateKey"] = "PRIVATE-KEY-DATA"
	encoded, err := json.Marshal(tampered)
	if err != nil {
		t.Fatalf("encode tampered readback: %v", err)
	}
	configMap, err := client.CoreV1().ConfigMaps(testNamespace).Get(context.Background(), AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get readback ConfigMap: %v", err)
	}
	configMap.Data[AssetReadbackKey] = string(encoded)
	if _, err := client.CoreV1().ConfigMaps(testNamespace).Update(context.Background(), configMap, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("store tampered readback: %v", err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("second Reconcile() error = %v", err)
	}
	document, output := readReadback(t, client)
	for _, key := range []string{"tls.crt", "tls.key"} {
		if _, ok := document[key]; ok {
			t.Fatalf("readback.json still contains unknown field %q: %s", key, output)
		}
	}
	for _, material := range []string{"BEGIN CERTIFICATE", "BEGIN PRIVATE KEY", "PRIVATE-KEY-DATA"} {
		if strings.Contains(output, material) {
			t.Fatalf("readback.json still contains sensitive material %q: %s", material, output)
		}
	}
	allowed := map[string]bool{"schemaVersion": true, "secret": true, "bffPods": true, "generatedAt": true}
	if len(document) != len(allowed) {
		t.Fatalf("readback.json keys = %v, want schemaVersion, secret, bffPods and generatedAt", document)
	}
	for key := range document {
		if !allowed[key] {
			t.Fatalf("readback.json has unexpected key %q", key)
		}
	}
	if secret, ok := document["secret"].(map[string]any); !ok || len(secret) != 4 {
		t.Fatalf("readback.json secret = %v, want only the allowed fields", document["secret"])
	} else if _, ok := secret["privateKey"]; ok {
		t.Fatalf("readback.json secret still has unknown privateKey: %v", secret)
	}
}

func TestReconcileReplacesReadbackWithTrailingJSON(t *testing.T) {
	client := newFixture()
	reconciler := newTestReconciler(t, client)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("first Reconcile() error = %v", err)
	}
	_, baseline := readReadback(t, client)
	configMap, err := client.CoreV1().ConfigMaps(testNamespace).Get(context.Background(), AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get readback ConfigMap: %v", err)
	}
	configMap.Data[AssetReadbackKey] = baseline + ` {"privateKey":"PRIVATE-KEY-DATA"}`
	if _, err := client.CoreV1().ConfigMaps(testNamespace).Update(context.Background(), configMap, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("store trailing content readback: %v", err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("second Reconcile() error = %v", err)
	}
	_, output := readReadback(t, client)
	if strings.Contains(output, "privateKey") || strings.Contains(output, "PRIVATE-KEY-DATA") {
		t.Fatalf("readback.json still contains trailing content: %s", output)
	}
}

func TestReconcileReplacesReadbackWithDuplicateJSONKeys(t *testing.T) {
	client := newFixture()
	reconciler := newTestReconciler(t, client)
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("first Reconcile() error = %v", err)
	}
	_, baseline := readReadback(t, client)
	duplicate := strings.Replace(baseline, `"schemaVersion":1`, `"schemaVersion":1,"schemaVersion":1`, 1)
	if duplicate == baseline {
		t.Fatalf("baseline readback lacks schemaVersion: %s", baseline)
	}
	configMap, err := client.CoreV1().ConfigMaps(testNamespace).Get(context.Background(), AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get readback ConfigMap: %v", err)
	}
	configMap.Data[AssetReadbackKey] = duplicate
	if _, err := client.CoreV1().ConfigMaps(testNamespace).Update(context.Background(), configMap, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("store duplicate-key readback: %v", err)
	}
	if err := reconciler.Reconcile(context.Background()); err != nil {
		t.Fatalf("second Reconcile() error = %v", err)
	}
	_, output := readReadback(t, client)
	if strings.Count(output, `"schemaVersion"`) != 1 {
		t.Fatalf("readback.json still contains duplicate keys: %s", output)
	}
}

func TestReconcileSurfacesReadbackWriteFailures(t *testing.T) {
	conflict := apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, AssetReadbackConfigMap, errors.New("stale resourceVersion"))
	client := newFixture()
	client.Tracker().Add(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: AssetReadbackConfigMap, Namespace: testNamespace, ResourceVersion: "3"},
		Data:       map[string]string{AssetReadbackKey: "stale"},
	})
	client.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, conflict
	})
	err := newTestReconciler(t, client).Reconcile(context.Background())
	if err == nil || !strings.Contains(err.Error(), "update asset TLS readback ConfigMap") || !apierrors.IsConflict(err) {
		t.Fatalf("Reconcile() error = %v, want conflict from update", err)
	}
}

func TestRunRequiresPositiveInterval(t *testing.T) {
	client := newFixture()
	if err := newTestReconciler(t, client).Run(context.Background(), 0); err == nil {
		t.Fatal("Run() error = nil, want positive interval error")
	}
	assertNoReadback(t, client)
}

func TestRunReconcilesUntilCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := newFixture()
	client.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		a := action.(k8stesting.CreateAction)
		cancel()
		obj, _ := a.GetObject().DeepCopyObject().(runtime.Object)
		return false, obj, nil
	})
	if err := newTestReconciler(t, client).Run(ctx, time.Millisecond); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	readReadback(t, client)
}

func TestRunRetriesAfterReconcileError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := newFixture()
	attempts := 0
	client.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		attempts++
		if attempts == 1 {
			return true, nil, errors.New("temporary failure")
		}
		cancel()
		return true, nil, errors.New("stop")
	})
	if err := newTestReconciler(t, client).Run(ctx, time.Millisecond); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if attempts < 2 {
		t.Fatalf("attempts = %d, want retry after failure", attempts)
	}
}

func TestNewRejectsIncompleteConfig(t *testing.T) {
	if _, err := New(Config{Namespace: testNamespace}); err == nil {
		t.Fatal("New() error = nil, want client error")
	}
	if _, err := New(Config{Client: newFixture()}); err == nil {
		t.Fatal("New() error = nil, want namespace error")
	}
}

func replaceSlice(t *testing.T, client *fake.Clientset, slice *discoveryv1.EndpointSlice) {
	t.Helper()
	if err := client.Tracker().Update(schema.GroupVersionResource{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}, slice, testNamespace); err != nil {
		t.Fatalf("update EndpointSlice: %v", err)
	}
}

func replaceService(t *testing.T, client *fake.Clientset, service *corev1.Service) {
	t.Helper()
	if err := client.Tracker().Update(schema.GroupVersionResource{Version: "v1", Resource: "services"}, service, testNamespace); err != nil {
		t.Fatalf("update Service: %v", err)
	}
}

func replaceSecret(t *testing.T, client *fake.Clientset, secret *corev1.Secret) {
	t.Helper()
	if err := client.Tracker().Update(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, secret, testNamespace); err != nil {
		t.Fatalf("update Secret: %v", err)
	}
}

func replacePod(t *testing.T, client *fake.Clientset, pod *corev1.Pod) {
	t.Helper()
	if err := client.Tracker().Update(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, pod, testNamespace); err != nil {
		t.Fatalf("update Pod: %v", err)
	}
}
