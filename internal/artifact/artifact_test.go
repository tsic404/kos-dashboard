package artifact_test

import (
	"os"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/tsic404/kos-sdk/packaging"
	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/pkg/extension"

	"github.com/tsic404/kos-dashboard/internal/artifact"
	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// TestBuild__PacksAPackageTheControlPlaneLoads drives the produced archive
// through the kernel's own reader: the digest matches, the declaration loads,
// and the loaded class keeps the object-form application reference and the
// desktop page. An archive only the author can read would never register the
// desktop surface (KOSD-C-17, KOSD-C-98).
func TestBuild__PacksAPackageTheControlPlaneLoads(t *testing.T) {
	pkg, archive, err := artifact.Build()
	if err != nil {
		t.Fatalf("build the package: %v", err)
	}
	if _, err := packaging.Verify(archive, pkg.Digest); err != nil {
		t.Fatalf("verify the archive: %v", err)
	}
	read, err := extension.Read(archive)
	if err != nil {
		t.Fatalf("read the archive as the control plane does: %v", err)
	}
	if read.Digest != pkg.Digest.String() {
		t.Fatalf("control plane read digest %s, the packer wrote %s", read.Digest, pkg.Digest)
	}
	loaded, err := read.Declaration.Load()
	if err != nil {
		t.Fatalf("load the declaration: %v", err)
	}
	if loaded.Identifier != dock.Identifier || loaded.Version != dock.Version {
		t.Fatalf("loaded declaration = %s %s, want %s %s",
			loaded.Identifier, loaded.Version, dock.Identifier, dock.Version)
	}
	if loaded.FrameworkVersion != dock.FrameworkVersion {
		t.Fatalf("loaded framework version = %q, want %q", loaded.FrameworkVersion, dock.FrameworkVersion)
	}
	if len(loaded.Contributions.ObjectClasses) != 1 {
		t.Fatalf("loaded object classes = %+v, want the desktop entry class", loaded.Contributions.ObjectClasses)
	}
	references := loaded.Contributions.ObjectClasses[0].References
	want := extension.Reference{Path: dock.ApplicationRefPath, Group: api.Group, Kind: dock.ApplicationKind}
	if len(references) != 1 || references[0] != want {
		t.Fatalf("loaded references = %+v, want %+v", references, want)
	}
	if len(loaded.Contributions.Pages) != 1 || loaded.Contributions.Pages[0].ID != dock.PageID {
		t.Fatalf("loaded pages = %+v, want the desktop page", loaded.Contributions.Pages)
	}
}

// TestWrite__NamesThePackageAndDigestTheInstallObjectCarries pins the release
// contract: the archive is named after the extension and version, the sidecar
// carries that archive's digest, and the system component object names both so
// the control plane installs exactly the bytes the build verified (KOSD-C-17).
func TestWrite__NamesThePackageAndDigestTheInstallObjectCarries(t *testing.T) {
	dir := t.TempDir()
	result, err := artifact.Write(dir)
	if err != nil {
		t.Fatalf("write the package: %v", err)
	}
	if filepath.Base(result.Archive) != "kos-dashboard-"+dock.Version+".tar.gz" {
		t.Fatalf("archive name = %s, want kos-dashboard-%s.tar.gz", result.Archive, dock.Version)
	}

	archive, err := os.ReadFile(result.Archive)
	if err != nil {
		t.Fatalf("read the archive: %v", err)
	}
	sidecar, err := os.ReadFile(result.Digest)
	if err != nil {
		t.Fatalf("read the digest sidecar: %v", err)
	}
	digest := string(sidecar[:len(sidecar)-1])
	if digest == "" || len(sidecar) == len(digest) || sidecar[len(sidecar)-1] != '\n' {
		t.Fatalf("digest sidecar = %q, want one digest and a newline", sidecar)
	}
	if _, err := packaging.Verify(archive, packaging.Digest(digest)); err != nil {
		t.Fatalf("the sidecar digest does not cover the written archive: %v", err)
	}

	componentBytes, err := os.ReadFile(result.Component)
	if err != nil {
		t.Fatalf("read the system component: %v", err)
	}
	var component map[string]any
	if err := yaml.Unmarshal(componentBytes, &component); err != nil {
		t.Fatalf("decode the system component: %v", err)
	}
	metadata, _ := component["metadata"].(map[string]any)
	if metadata["name"] != dock.Identifier {
		t.Fatalf("component name = %v, want %s", metadata["name"], dock.Identifier)
	}
	labels, _ := metadata["labels"].(map[string]any)
	if labels["managed-by"] != "kosd" {
		t.Fatalf("component labels = %v, want the installer attribution", labels)
	}
	spec, _ := component["spec"].(map[string]any)
	pkg, _ := spec["package"].(map[string]any)
	if pkg["reference"] != filepath.Base(result.Archive) {
		t.Fatalf("component reference = %v, want %s", pkg["reference"], filepath.Base(result.Archive))
	}
	if pkg["digest"] != digest {
		t.Fatalf("component digest = %v, want %s", pkg["digest"], digest)
	}
}
