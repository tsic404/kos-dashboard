// Package assetsreadback writes the asset TLS readback ConfigMap that proves
// every ready BFF Pod is serving the currently delivered Secret.
package assetsreadback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"reflect"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

const (
	AssetTLSSecretName         = "kos-dashboard-assets-tls"
	AssetServiceName           = "kos-dashboard-assets"
	AssetReadbackConfigMap     = "kos-dashboard-assets-tls-readback"
	AssetReadbackKey           = "readback.json"
	AssetTLSMountPath          = "/run/kos-dashboard/assets-tls/"
	BFFContainerName           = "kos-dashboard"
	AssetCertVersionAnnotation = "kos.tsic.top/asset-cert-version"
	AssetCAVersionAnnotation   = "kos.tsic.top/asset-ca-version"
	InstallationUIDAnnotation  = "kos.tsic.top/installation-uid"
	ReadbackSchemaVersion      = 1
)

var assetFileNames = []string{"tls.crt", "tls.key", "ca.crt"}

// Config supplies the API client and the namespace where the installation
// delivers the asset Secret and expects the readback ConfigMap.
type Config struct {
	Client    kubernetes.Interface
	Namespace string
	Now       func() time.Time
	Logger    *slog.Logger
}

// Reconciler writes one readback snapshot from the live Secret,
// EndpointSlices, and proven ready BFF Pods.
type Reconciler struct {
	client    kubernetes.Interface
	namespace string
	now       func() time.Time
	logger    *slog.Logger
}

// New validates the client configuration before a reconcile loop starts.
func New(config Config) (*Reconciler, error) {
	if config.Client == nil {
		return nil, errors.New("assets readback needs a Kubernetes client")
	}
	if config.Namespace == "" {
		return nil, errors.New("assets readback needs a namespace")
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	logger := config.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Reconciler{
		client:    config.Client,
		namespace: config.Namespace,
		now:       now,
		logger:    logger,
	}, nil
}

type readbackDocument struct {
	SchemaVersion int            `json:"schemaVersion"`
	Secret        readbackSecret `json:"secret"`
	BFFPods       []readbackPod  `json:"bffPods"`
	GeneratedAt   string         `json:"generatedAt"`
}

type readbackSecret struct {
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	CertVersion     string `json:"asset-cert-version"`
	CAVersion       string `json:"asset-ca-version"`
}

type readbackPod struct {
	UID       string   `json:"uid"`
	Container string   `json:"container"`
	MountPath string   `json:"mountPath"`
	Filenames []string `json:"filenames"`
}

// Reconcile writes a readback only after every ready BFF Pod proves the
// current Secret delivery. A mismatch leaves an existing ConfigMap alone: the
// installation treats its stale content as not matching the live Secret.
func (r *Reconciler) Reconcile(ctx context.Context) error {
	secret, err := r.client.CoreV1().Secrets(r.namespace).Get(ctx, AssetTLSSecretName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get asset TLS Secret: %w", err)
	}
	if err := validateSecret(secret); err != nil {
		return err
	}
	service, err := r.client.CoreV1().Services(r.namespace).Get(ctx, AssetServiceName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("get asset Service: %w", err)
	}
	slices, err := r.client.DiscoveryV1().EndpointSlices(r.namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.Set{discoveryv1.LabelServiceName: AssetServiceName}.String(),
	})
	if err != nil {
		return fmt.Errorf("list asset EndpointSlices: %w", err)
	}
	pods, err := r.proveReadyPods(ctx, service, slices.Items)
	if err != nil {
		return err
	}
	document := readbackDocument{
		SchemaVersion: ReadbackSchemaVersion,
		Secret: readbackSecret{
			UID:             string(secret.UID),
			ResourceVersion: secret.ResourceVersion,
			CertVersion:     secret.Annotations[AssetCertVersionAnnotation],
			CAVersion:       secret.Annotations[AssetCAVersionAnnotation],
		},
		BFFPods:     pods,
		GeneratedAt: r.now().UTC().Format(time.RFC3339),
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("encode readback: %w", err)
	}
	return r.writeReadback(ctx, document, string(encoded))
}

func validateSecret(secret *corev1.Secret) error {
	if secret.Type != corev1.SecretTypeTLS {
		return fmt.Errorf("asset TLS Secret has type %q, want %q", secret.Type, corev1.SecretTypeTLS)
	}
	if len(secret.Data) != len(assetFileNames) {
		return fmt.Errorf("asset TLS Secret has %d data keys, want %d", len(secret.Data), len(assetFileNames))
	}
	for _, name := range assetFileNames {
		if len(secret.Data[name]) == 0 {
			return fmt.Errorf("asset TLS Secret key %s is missing or empty", name)
		}
	}
	if secret.Annotations[AssetCertVersionAnnotation] == "" {
		return fmt.Errorf("asset TLS Secret has no %s annotation", AssetCertVersionAnnotation)
	}
	if secret.Annotations[AssetCAVersionAnnotation] == "" {
		return fmt.Errorf("asset TLS Secret has no %s annotation", AssetCAVersionAnnotation)
	}
	if secret.Annotations[InstallationUIDAnnotation] == "" {
		return fmt.Errorf("asset TLS Secret has no %s annotation", InstallationUIDAnnotation)
	}
	return nil
}

func (r *Reconciler) proveReadyPods(ctx context.Context, service *corev1.Service, slices []discoveryv1.EndpointSlice) ([]readbackPod, error) {
	if len(service.Spec.Selector) == 0 {
		return nil, fmt.Errorf("asset Service %s has no selector", service.Name)
	}
	ready := map[types.UID]string{}
	for index := range slices {
		slice := &slices[index]
		if !ownedByService(slice, service) {
			continue
		}
		for _, endpoint := range slice.Endpoints {
			if endpoint.Conditions.Ready == nil || !*endpoint.Conditions.Ready {
				continue
			}
			if endpoint.Conditions.Terminating != nil && *endpoint.Conditions.Terminating {
				continue
			}
			target := endpoint.TargetRef
			if target == nil || target.Kind != "Pod" || target.Namespace != r.namespace || target.Name == "" || target.UID == "" {
				return nil, fmt.Errorf("ready asset endpoint in EndpointSlice %s has no complete Pod targetRef", slice.Name)
			}
			if existing, ok := ready[target.UID]; ok && existing != target.Name {
				return nil, fmt.Errorf("asset EndpointSlices name two Pods for UID %s", target.UID)
			}
			ready[target.UID] = target.Name
		}
	}
	if len(ready) == 0 {
		return nil, errors.New("asset Service has no ready BFF Pod")
	}
	uids := make([]string, 0, len(ready))
	for uid := range ready {
		uids = append(uids, string(uid))
	}
	sort.Strings(uids)
	proved := make([]readbackPod, 0, len(uids))
	for _, uid := range uids {
		entry, err := r.provePod(ctx, service, types.UID(uid), ready[types.UID(uid)])
		if err != nil {
			return nil, err
		}
		proved = append(proved, entry)
	}
	return proved, nil
}

func (r *Reconciler) provePod(ctx context.Context, service *corev1.Service, uid types.UID, name string) (readbackPod, error) {
	pod, err := r.client.CoreV1().Pods(r.namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return readbackPod{}, fmt.Errorf("get asset BFF Pod %s: %w", name, err)
	}
	if pod.UID != uid {
		return readbackPod{}, fmt.Errorf("Pod %s UID %s does not match EndpointSlice targetRef UID %s", name, pod.UID, uid)
	}
	if !podReady(pod) {
		return readbackPod{}, fmt.Errorf("BFF Pod %s is not ready", name)
	}
	for key, value := range service.Spec.Selector {
		if pod.Labels[key] != value {
			return readbackPod{}, fmt.Errorf("BFF Pod %s is not selected by Service %s", name, service.Name)
		}
	}
	if err := provePodMount(pod); err != nil {
		return readbackPod{}, fmt.Errorf("BFF Pod %s: %w", name, err)
	}
	filenames := append([]string(nil), assetFileNames...)
	return readbackPod{
		UID:       string(uid),
		Container: BFFContainerName,
		MountPath: AssetTLSMountPath,
		Filenames: filenames,
	}, nil
}

func ownedByService(slice *discoveryv1.EndpointSlice, service *corev1.Service) bool {
	if slice.Labels[discoveryv1.LabelServiceName] != service.Name {
		return false
	}
	for _, owner := range slice.OwnerReferences {
		if owner.Kind == "Service" && owner.Name == service.Name && owner.UID == service.UID {
			return true
		}
	}
	return false
}

func podReady(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func provePodMount(pod *corev1.Pod) error {
	var assetVolume *corev1.Volume
	for index := range pod.Spec.Volumes {
		volume := &pod.Spec.Volumes[index]
		if !referencesAssetSecret(volume) {
			continue
		}
		if assetVolume != nil {
			return errors.New("more than one volume references the asset TLS Secret")
		}
		assetVolume = volume
	}
	if assetVolume == nil || assetVolume.Secret == nil {
		return errors.New("no Secret volume mounts the asset TLS Secret")
	}
	if assetVolume.Secret.SecretName != AssetTLSSecretName {
		return errors.New("asset TLS volume projects the wrong Secret")
	}
	if err := proveSecretItems(assetVolume.Secret); err != nil {
		return err
	}
	var bff *corev1.Container
	for index := range pod.Spec.Containers {
		container := &pod.Spec.Containers[index]
		if container.Name == BFFContainerName {
			if bff != nil {
				return fmt.Errorf("Pod has more than one %s container", BFFContainerName)
			}
			bff = container
		}
	}
	if bff == nil {
		return fmt.Errorf("Pod has no %s container", BFFContainerName)
	}
	mounts := 0
	for _, mount := range bff.VolumeMounts {
		if mount.Name != assetVolume.Name {
			continue
		}
		mounts++
		if path.Clean(mount.MountPath) != path.Clean(AssetTLSMountPath) {
			return fmt.Errorf("asset TLS volume mounts at %s, want %s", mount.MountPath, AssetTLSMountPath)
		}
		if !mount.ReadOnly {
			return errors.New("asset TLS volume is not mounted read-only")
		}
		if mount.SubPath != "" || mount.SubPathExpr != "" {
			return errors.New("asset TLS volume cannot use a subPath")
		}
	}
	if mounts != 1 {
		return errors.New("BFF container must mount the asset TLS volume exactly once")
	}
	for index := range pod.Spec.Containers {
		container := &pod.Spec.Containers[index]
		if container.Name == BFFContainerName {
			continue
		}
		if err := proveNoAssetAccess(container.Name, assetVolume.Name, container.VolumeMounts, container.EnvFrom, container.Env); err != nil {
			return err
		}
	}
	for index := range pod.Spec.InitContainers {
		container := &pod.Spec.InitContainers[index]
		if err := proveNoAssetAccess(container.Name, assetVolume.Name, container.VolumeMounts, container.EnvFrom, container.Env); err != nil {
			return err
		}
	}
	for index := range pod.Spec.EphemeralContainers {
		container := &pod.Spec.EphemeralContainers[index]
		if err := proveNoAssetAccess(container.Name, assetVolume.Name, container.VolumeMounts, container.EnvFrom, container.Env); err != nil {
			return err
		}
	}
	return nil
}

func referencesAssetSecret(volume *corev1.Volume) bool {
	if volume.Secret != nil && volume.Secret.SecretName == AssetTLSSecretName {
		return true
	}
	if volume.Projected != nil {
		for _, source := range volume.Projected.Sources {
			if source.Secret != nil && source.Secret.Name == AssetTLSSecretName {
				return true
			}
		}
	}
	return false
}

func proveSecretItems(secret *corev1.SecretVolumeSource) error {
	if len(secret.Items) == 0 {
		return nil
	}
	if len(secret.Items) != len(assetFileNames) {
		return fmt.Errorf("asset TLS volume projects %d files, want %d", len(secret.Items), len(assetFileNames))
	}
	seen := map[string]bool{}
	for _, item := range secret.Items {
		filename := item.Path
		if filename == "" {
			filename = item.Key
		}
		if filename != item.Key || !isAssetFileName(item.Key) || seen[item.Key] {
			return fmt.Errorf("asset TLS volume projects unexpected file %s to %s", item.Key, filename)
		}
		seen[item.Key] = true
	}
	for _, name := range assetFileNames {
		if !seen[name] {
			return fmt.Errorf("asset TLS volume does not project %s", name)
		}
	}
	return nil
}

func isAssetFileName(name string) bool {
	for _, candidate := range assetFileNames {
		if name == candidate {
			return true
		}
	}
	return false
}

func proveNoAssetAccess(containerName, volumeName string, mounts []corev1.VolumeMount, envFrom []corev1.EnvFromSource, env []corev1.EnvVar) error {
	for _, mount := range mounts {
		if mount.Name == volumeName {
			return fmt.Errorf("container %s can read the asset TLS volume", containerName)
		}
	}
	for _, source := range envFrom {
		if source.SecretRef != nil && source.SecretRef.Name == AssetTLSSecretName {
			return fmt.Errorf("container %s reads the asset TLS Secret through envFrom", containerName)
		}
	}
	for _, item := range env {
		if item.ValueFrom != nil && item.ValueFrom.SecretKeyRef != nil && item.ValueFrom.SecretKeyRef.Name == AssetTLSSecretName {
			return fmt.Errorf("container %s reads the asset TLS Secret through an environment variable", containerName)
		}
	}
	return nil
}

func (r *Reconciler) writeReadback(ctx context.Context, document readbackDocument, encoded string) error {
	configMaps := r.client.CoreV1().ConfigMaps(r.namespace)
	existing, err := configMaps.Get(ctx, AssetReadbackConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err := configMaps.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: AssetReadbackConfigMap, Namespace: r.namespace},
			Data:       map[string]string{AssetReadbackKey: encoded},
		}, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("create asset TLS readback ConfigMap: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get asset TLS readback ConfigMap: %w", err)
	}
	if readbackMatches(existing, document) {
		return nil
	}
	next := existing.DeepCopy()
	next.Data = map[string]string{AssetReadbackKey: encoded}
	if _, err := configMaps.Update(ctx, next, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("update asset TLS readback ConfigMap: %w", err)
	}
	return nil
}

func readbackMatches(existing *corev1.ConfigMap, document readbackDocument) bool {
	if len(existing.Data) != 1 {
		return false
	}
	encoded, ok := existing.Data[AssetReadbackKey]
	if !ok {
		return false
	}
	current, err := decodeReadbackDocument(encoded)
	if err != nil || current.GeneratedAt == "" {
		return false
	}
	canonical, err := json.Marshal(current)
	if err != nil || string(canonical) != encoded {
		return false
	}
	if _, err := time.Parse(time.RFC3339, current.GeneratedAt); err != nil {
		return false
	}
	current.GeneratedAt = ""
	document.GeneratedAt = ""
	return reflect.DeepEqual(current, document)
}

func decodeReadbackDocument(encoded string) (readbackDocument, error) {
	decoder := json.NewDecoder(bytes.NewReader([]byte(encoded)))
	decoder.DisallowUnknownFields()
	var document readbackDocument
	if err := decoder.Decode(&document); err != nil {
		return readbackDocument{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return readbackDocument{}, errors.New("readback JSON has trailing content")
		}
		return readbackDocument{}, err
	}
	return document, nil
}

// Run reconciles immediately and then on each interval until ctx is canceled.
func (r *Reconciler) Run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		return fmt.Errorf("readback reconcile interval must be positive, got %s", interval)
	}
	reconcile := func() {
		if err := r.Reconcile(ctx); err != nil && ctx.Err() == nil {
			r.logger.Warn("asset TLS readback is not ready", "error", err)
		}
	}
	reconcile()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			reconcile()
		}
	}
}
