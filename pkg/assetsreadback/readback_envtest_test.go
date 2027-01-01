//go:build envtest

// Package assetsreadback_test verifies the asset TLS readback controller
// against a real API server: it writes the readback only when every ready BFF
// Pod proves the delivered Secret, and it updates the snapshot after rotation.
package assetsreadback_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/tsic404/kos-dashboard/pkg/assetsreadback"
	"github.com/tsic404/kosd/tests/integration/harness"
)

func TestReadbackMatchesLiveSecretAndRotates(t *testing.T) {
	cluster := harness.StartBare(t)
	ctx := context.Background()
	kube := cluster.Kube
	namespace := "assets-readback-e2e"
	if _, err := kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create Namespace: %v", err)
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      assetsreadback.AssetTLSSecretName,
			Namespace: namespace,
			Annotations: map[string]string{
				assetsreadback.AssetCertVersionAnnotation: "cert-v1",
				assetsreadback.AssetCAVersionAnnotation:   "ca-v1",
				assetsreadback.InstallationUIDAnnotation:  "install-uid",
			},
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{
			"tls.crt": []byte("CERTIFICATE-DATA"),
			"tls.key": []byte("PRIVATE-KEY-DATA"),
			"ca.crt":  []byte("CA-DATA"),
		},
	}
	secret, err := kube.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create Secret: %v", err)
	}
	createdService, err := kube.CoreV1().Services(namespace).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: assetsreadback.AssetServiceName, Namespace: namespace},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "kos-dashboard"},
			Ports:    []corev1.ServicePort{{Name: "https", Port: 8443}},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create Service: %v", err)
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "bff",
			Namespace: namespace,
			Labels:    map[string]string{"app": "kos-dashboard"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name:  assetsreadback.BFFContainerName,
				Image: "example.test/bff:1",
				VolumeMounts: []corev1.VolumeMount{{
					Name:      "assets-tls",
					MountPath: "/run/kos-dashboard/assets-tls",
					ReadOnly:  true,
				}},
			}},
			Volumes: []corev1.Volume{{
				Name: "assets-tls",
				VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
					SecretName: assetsreadback.AssetTLSSecretName,
					Items: []corev1.KeyToPath{
						{Key: "tls.crt", Path: "tls.crt"},
						{Key: "tls.key", Path: "tls.key"},
						{Key: "ca.crt", Path: "ca.crt"},
					},
				}},
			}},
		},
	}
	pod, err = kube.CoreV1().Pods(namespace).Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create Pod: %v", err)
	}
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	pod, err = kube.CoreV1().Pods(namespace).UpdateStatus(ctx, pod, metav1.UpdateOptions{})
	if err != nil {
		t.Fatalf("mark Pod ready: %v", err)
	}
	ready := true
	terminating := false
	addressType := discoveryv1.AddressTypeIPv4
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "assets-slice",
			Namespace: namespace,
			Labels:    map[string]string{discoveryv1.LabelServiceName: assetsreadback.AssetServiceName},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "v1",
				Kind:       "Service",
				Name:       createdService.Name,
				UID:        createdService.UID,
			}},
		},
		AddressType: addressType,
		Endpoints: []discoveryv1.Endpoint{{
			Addresses:  []string{"10.0.0.1"},
			Conditions: discoveryv1.EndpointConditions{Ready: &ready, Terminating: &terminating},
			TargetRef: &corev1.ObjectReference{
				Kind:      "Pod",
				Namespace: namespace,
				Name:      pod.Name,
				UID:       pod.UID,
			},
		}},
	}
	slice, err = kube.DiscoveryV1().EndpointSlices(namespace).Create(ctx, slice, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create EndpointSlice: %v", err)
	}

	reconciler, err := assetsreadback.New(assetsreadback.Config{Client: kube, Namespace: namespace})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := reconciler.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	configMap, err := kube.CoreV1().ConfigMaps(namespace).Get(ctx, assetsreadback.AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get readback ConfigMap: %v", err)
	}
	decode := func(configMap *corev1.ConfigMap) map[string]any {
		t.Helper()
		if len(configMap.Data) != 1 {
			t.Fatalf("readback data keys = %v, want only %s", configMap.Data, assetsreadback.AssetReadbackKey)
		}
		var document map[string]any
		if err := json.Unmarshal([]byte(configMap.Data[assetsreadback.AssetReadbackKey]), &document); err != nil {
			t.Fatalf("readback.json error = %v", err)
		}
		if body := configMap.Data[assetsreadback.AssetReadbackKey]; strings.Contains(body, "CERTIFICATE-DATA") || strings.Contains(body, "PRIVATE-KEY-DATA") {
			t.Fatalf("readback.json contains certificate or key material: %s", body)
		}
		return document
	}
	assertMatches := func(document map[string]any, wantSecret *corev1.Secret, wantPod *corev1.Pod, wantCert, wantCA string) {
		t.Helper()
		if document["schemaVersion"] != float64(1) {
			t.Fatalf("schemaVersion = %v", document["schemaVersion"])
		}
		secretEntry := document["secret"].(map[string]any)
		if secretEntry["uid"] != string(wantSecret.UID) || secretEntry["resourceVersion"] != wantSecret.ResourceVersion ||
			secretEntry["asset-cert-version"] != wantCert || secretEntry["asset-ca-version"] != wantCA {
			t.Fatalf("secret entry = %v, want live Secret UID/RV/versions", secretEntry)
		}
		pods := document["bffPods"].([]any)
		if len(pods) != 1 {
			t.Fatalf("bffPods = %v, want one ready Pod", pods)
		}
		entry := pods[0].(map[string]any)
		if entry["uid"] != string(wantPod.UID) || entry["container"] != assetsreadback.BFFContainerName ||
			entry["mountPath"] != assetsreadback.AssetTLSMountPath {
			t.Fatalf("bffPod entry = %v", entry)
		}
		filenames := entry["filenames"].([]any)
		if len(filenames) != 3 || filenames[0] != "tls.crt" || filenames[1] != "tls.key" || filenames[2] != "ca.crt" {
			t.Fatalf("bffPod filenames = %v, want tls.crt, tls.key, ca.crt", filenames)
		}
		live, err := kube.CoreV1().Pods(namespace).Get(ctx, wantPod.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get live BFF Pod: %v", err)
		}
		if live.UID != wantPod.UID || live.DeletionTimestamp != nil {
			t.Fatalf("readback BFF Pod UID %s is not live", entry["uid"])
		}
		hasContainer := false
		for _, container := range live.Spec.Containers {
			if container.Name == entry["container"] {
				hasContainer = true
			}
		}
		if !hasContainer {
			t.Fatalf("readback BFF container %v is absent from its Pod", entry["container"])
		}
		if _, err := time.Parse(time.RFC3339, document["generatedAt"].(string)); err != nil {
			t.Fatalf("generatedAt = %v, want RFC3339", document["generatedAt"])
		}
	}
	assertMatches(decode(configMap), secret, pod, "cert-v1", "ca-v1")
	previous := configMap.ResourceVersion

	rotated := secret.DeepCopy()
	rotated.Annotations[assetsreadback.AssetCertVersionAnnotation] = "cert-v2"
	rotated.Annotations[assetsreadback.AssetCAVersionAnnotation] = "ca-v2"
	rotated.Data["tls.crt"] = []byte("NEW-CERTIFICATE-DATA")
	secret, err = kube.CoreV1().Secrets(namespace).Update(ctx, rotated, metav1.UpdateOptions{})
	if err != nil {
		t.Fatalf("rotate Secret: %v", err)
	}
	if err := reconciler.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile() after rotation error = %v", err)
	}
	configMap, err = kube.CoreV1().ConfigMaps(namespace).Get(ctx, assetsreadback.AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get rotated readback: %v", err)
	}
	if configMap.ResourceVersion == previous {
		t.Fatalf("readback resourceVersion unchanged at %s after rotation", previous)
	}
	assertMatches(decode(configMap), secret, pod, "cert-v2", "ca-v2")
	previousValue := configMap.Data[assetsreadback.AssetReadbackKey]

	ready = false
	slice.Endpoints[0].Conditions.Ready = &ready
	if _, err := kube.DiscoveryV1().EndpointSlices(namespace).Update(ctx, slice, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("mark endpoint unready: %v", err)
	}
	if err := reconciler.Reconcile(ctx); err == nil {
		t.Fatal("Reconcile() error = nil, want no ready Pod failure")
	}
	unchanged, err := kube.CoreV1().ConfigMaps(namespace).Get(ctx, assetsreadback.AssetReadbackConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get readback after failed proof: %v", err)
	}
	if unchanged.Data[assetsreadback.AssetReadbackKey] != previousValue || unchanged.ResourceVersion != configMap.ResourceVersion {
		t.Fatalf("failed proof changed readback: %v", unchanged.Data)
	}
}
