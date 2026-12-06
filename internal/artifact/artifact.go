// Package artifact builds the extension package kos-dashboard ships: the
// declaration in package dock, packed through kos-sdk, together with the system
// component object that asks the control plane to install it (KOSD-C-17).
//
// The package carries no UI asset: the desktop page's values come from this
// product's BFF projection, and every other surface belongs to the product that
// declares it (DASH-C-52). The packer writes the same structure a third-party
// extension ships, so a first-party product installs through the same channel
// and the digest covers the manifest exactly as the control plane reads it.
package artifact

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"

	"github.com/tsic404/kos-sdk/packaging"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// Output names the build writes. The archive name is the component's
// spec.package.reference, a path relative to the control plane's package
// directory; the digest sidecar is the value that reference is bound to.
const (
	// ComponentName is the file name of the system component object.
	ComponentName = "kos-dashboard-systemcomponent.yaml"
	// DigestSuffix is appended to the archive path for the digest sidecar.
	DigestSuffix = ".digest"
)

// Result is what one build wrote, in the order a release applies it.
type Result struct {
	// Archive is the package archive path.
	Archive string
	// Digest is the digest sidecar path.
	Digest string
	// Component is the system component object path.
	Component string
}

// ArchiveName returns the published file name of the package archive. The
// control plane reads it from its package directory, so the system component
// names this name and nothing else (KOSD-C-17).
func ArchiveName() string {
	return fmt.Sprintf("%s-%s.tar.gz", dock.Identifier, dock.Version)
}

// Declaration returns the declaration document the packer validates. The
// packer reads a decoded JSON document, so the kernel declaration is
// round-tripped rather than handed over as a Go value; both sides then judge
// the same field set (KOSD-C-18).
func Declaration() (map[string]any, error) {
	encoded, err := json.Marshal(dock.Declaration())
	if err != nil {
		return nil, fmt.Errorf("encode the declaration: %w", err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		return nil, fmt.Errorf("decode the declaration: %w", err)
	}
	return document, nil
}

// Build packs the declaration and returns the package together with its
// archive bytes. The produced archive is verified with the same structure and
// digest check an install path runs, so a caller never holds an artifact the
// control plane would refuse.
func Build() (packaging.Package, []byte, error) {
	document, err := Declaration()
	if err != nil {
		return packaging.Package{}, nil, err
	}
	pkg, archive, err := packaging.Pack(document, nil)
	if err != nil {
		return packaging.Package{}, nil, err
	}
	verified, err := packaging.Verify(archive, pkg.Digest)
	if err != nil {
		return packaging.Package{}, nil, fmt.Errorf("verify the packed artifact: %w", err)
	}
	if verified.Digest != pkg.Digest {
		return packaging.Package{}, nil, fmt.Errorf(
			"verify read digest %s, the packer wrote %s", verified.Digest, pkg.Digest)
	}
	return pkg, archive, nil
}

// SystemComponent renders the cluster-scoped object that installs this package.
// It carries the attribution marker the installer reads: an unmarked component
// is not taken over, so the object cannot install anything (KOSD-C-02,
// KOSD-C-17).
func SystemComponent(digest string) ([]byte, error) {
	object := map[string]any{
		"apiVersion": "kos.tsic.top/v1beta1",
		"kind":       "SystemComponent",
		"metadata": map[string]any{
			"name":   dock.Identifier,
			"labels": map[string]any{"managed-by": "kosd"},
		},
		"spec": map[string]any{
			"package": map[string]any{
				"reference": ArchiveName(),
				"digest":    digest,
			},
		},
	}
	encoded, err := yaml.Marshal(object)
	if err != nil {
		return nil, fmt.Errorf("encode the system component: %w", err)
	}
	return encoded, nil
}

// Write builds the package and writes the archive, its digest sidecar and the
// system component object under dir.
func Write(dir string) (Result, error) {
	pkg, archive, err := Build()
	if err != nil {
		return Result{}, err
	}
	component, err := SystemComponent(pkg.Digest.String())
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Result{}, fmt.Errorf("create the output directory: %w", err)
	}
	result := Result{
		Archive:   filepath.Join(dir, ArchiveName()),
		Digest:    filepath.Join(dir, ArchiveName()+DigestSuffix),
		Component: filepath.Join(dir, ComponentName),
	}
	if err := os.WriteFile(result.Archive, archive, 0o644); err != nil {
		return Result{}, fmt.Errorf("write the package archive: %w", err)
	}
	if err := os.WriteFile(result.Digest, []byte(pkg.Digest+"\n"), 0o644); err != nil {
		return Result{}, fmt.Errorf("write the digest sidecar: %w", err)
	}
	if err := os.WriteFile(result.Component, component, 0o644); err != nil {
		return Result{}, fmt.Errorf("write the system component: %w", err)
	}
	return result, nil
}
