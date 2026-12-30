package artifact_test

import (
	"os"
	"path/filepath"
	"strings"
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
	want := extension.Reference{
		Path: dock.ApplicationRefPath, Group: api.Group, Kind: dock.ApplicationKind,
		MatchTargetUID: true,
	}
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

// TestArchiveName__IsTheReferenceTheComponentNames pins the published file
// name the control plane reads from its package directory and the system
// component references (KOSD-C-17).
func TestArchiveName__IsTheReferenceTheComponentNames(t *testing.T) {
	name := artifact.ArchiveName()
	want := "kos-dashboard-" + dock.Version + ".tar.gz"
	if name != want {
		t.Fatalf("archive name = %s, want %s", name, want)
	}
}

// TestDeclaration__RoundTripsTheKernelDeclarationThroughJSON checks the packer
// reads a decoded JSON document holding the same identity the kernel declares
// (KOSD-C-18).
func TestDeclaration__RoundTripsTheKernelDeclarationThroughJSON(t *testing.T) {
	document, err := artifact.Declaration()
	if err != nil {
		t.Fatalf("decode the declaration: %v", err)
	}
	identifier, _ := document["identifier"].(string)
	if identifier != dock.Identifier {
		t.Fatalf("identifier = %v, want %s", document["identifier"], dock.Identifier)
	}
	version, _ := document["version"].(string)
	if version != dock.Version {
		t.Fatalf("version = %v, want %s", document["version"], dock.Version)
	}
	framework, _ := document["frameworkVersion"].(string)
	if framework != dock.FrameworkVersion {
		t.Fatalf("frameworkVersion = %v, want %s", document["frameworkVersion"], dock.FrameworkVersion)
	}
	contributions, has := document["contributions"].(map[string]any)
	if !has || len(contributions) == 0 {
		t.Fatalf("declaration %v carries no contributions", document)
	}
}

// TestBuild__DigestMatchesWhatTheSidecarRecords checks Build returns the same
// digest the archive is verified with, so the sidecar binds the reference
// (KOSD-C-17).
func TestBuild__DigestMatchesWhatTheSidecarRecords(t *testing.T) {
	pkg, archive, err := artifact.Build()
	if err != nil {
		t.Fatalf("build the package: %v", err)
	}
	if len(archive) == 0 {
		t.Fatal("build returned an empty archive")
	}
	if pkg.Digest.String() == "" {
		t.Fatal("the package carries no digest")
	}
	verified, err := packaging.Verify(archive, pkg.Digest)
	if err != nil {
		t.Fatalf("verify the archive against the package digest: %v", err)
	}
	if verified.Digest != pkg.Digest {
		t.Fatalf("verified digest = %s, package digest = %s", verified.Digest, pkg.Digest)
	}
}

// TestSystemComponent__EncodesAScopedObjectWithTheAttributionMarker checks the
// rendered object is YAML the installer reads: cluster-scoped kind, the
// package reference and digest, and the managed-by marker an unmarked object
// lacks (KOSD-C-02, KOSD-C-17).
func TestSystemComponent__EncodesAScopedObjectWithTheAttributionMarker(t *testing.T) {
	encoded, err := artifact.SystemComponent("sha256:abc")
	if err != nil {
		t.Fatalf("render the system component: %v", err)
	}
	var object map[string]any
	if err := yaml.Unmarshal(encoded, &object); err != nil {
		t.Fatalf("decode the system component: %v", err)
	}
	if object["apiVersion"] != "kos.tsic.top/v1beta1" || object["kind"] != "SystemComponent" {
		t.Fatalf("object = %v, want a kos.tsic.top/v1beta1 SystemComponent", object)
	}
	metadata, _ := object["metadata"].(map[string]any)
	if metadata["name"] != dock.Identifier {
		t.Fatalf("component name = %v, want %s", metadata["name"], dock.Identifier)
	}
	labels, _ := metadata["labels"].(map[string]any)
	if labels["managed-by"] != "kosd" {
		t.Fatalf("labels = %v, want the kosd attribution", labels)
	}
	spec, _ := object["spec"].(map[string]any)
	pkg, _ := spec["package"].(map[string]any)
	if pkg["reference"] != artifact.ArchiveName() {
		t.Fatalf("reference = %v, want %s", pkg["reference"], artifact.ArchiveName())
	}
	if pkg["digest"] != "sha256:abc" {
		t.Fatalf("digest = %v, want sha256:abc", pkg["digest"])
	}
}

// TestWrite__CreatesTheOutputDirectoryAndWritesASidecarWithOneTrailingNewline
// checks the release writes the archive into a directory that does not exist
// yet, and the digest sidecar carries exactly one digest and a newline.
func TestWrite__CreatesTheOutputDirectoryAndWritesASidecarWithOneTrailingNewline(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "does", "not", "exist")
	result, err := artifact.Write(dir)
	if err != nil {
		t.Fatalf("write the package: %v", err)
	}
	archive, err := os.Stat(result.Archive)
	if err != nil {
		t.Fatalf("the archive was not written: %v", err)
	}
	if archive.Size() == 0 {
		t.Fatal("the written archive is empty")
	}
	sidecar, err := os.ReadFile(result.Digest)
	if err != nil {
		t.Fatalf("read the digest sidecar: %v", err)
	}
	if len(sidecar) == 0 || sidecar[len(sidecar)-1] != '\n' {
		t.Fatalf("digest sidecar = %q, want one digest and a newline", sidecar)
	}
	body := string(sidecar[:len(sidecar)-1])
	if strings.Contains(body, "\n") {
		t.Fatalf("digest sidecar = %q, want exactly one digest line", sidecar)
	}
	if _, err := os.Stat(result.Component); err != nil {
		t.Fatalf("the system component was not written: %v", err)
	}
}

// TestWrite__FailsWhenTheOutputDirectoryCannotBeCreated checks a write into a
// path whose parent is a file reports the create failure instead of serving a
// partial release (KOSD-C-17).
func TestWrite__FailsWhenTheOutputDirectoryCannotBeCreated(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "blocked")
	if err := os.WriteFile(blocked, []byte("a file"), 0o644); err != nil {
		t.Fatalf("write the blocking file: %v", err)
	}
	dir := filepath.Join(blocked, "subdir")
	if _, err := artifact.Write(dir); err == nil {
		t.Fatal("Write created an output directory under a file")
	}
}

// TestWrite__FailsWhenTheArchivePathCannotBeWritten checks a release into a
// directory where the archive path is occupied by a directory reports the
// write failure instead of writing a partial release.
func TestWrite__FailsWhenTheArchivePathCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	archivePath := filepath.Join(dir, artifact.ArchiveName())
	if err := os.MkdirAll(archivePath, 0o755); err != nil {
		t.Fatalf("block the archive path: %v", err)
	}
	if _, err := artifact.Write(dir); err == nil {
		t.Fatal("Write wrote an archive over a directory")
	}
}

// TestWrite__FailsWhenTheDigestSidecarPathCannotBeWritten checks a sidecar
// path occupied by a directory reports the write failure: without the sidecar
// the reference would name bytes no digest binds (KOSD-C-17).
func TestWrite__FailsWhenTheDigestSidecarPathCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	sidecarPath := filepath.Join(dir, artifact.ArchiveName()+artifact.DigestSuffix)
	if err := os.MkdirAll(sidecarPath, 0o755); err != nil {
		t.Fatalf("block the sidecar path: %v", err)
	}
	if _, err := artifact.Write(dir); err == nil {
		t.Fatal("Write wrote a digest over a directory")
	}
}

// TestWrite__FailsWhenTheComponentPathCannotBeWritten checks a component path
// occupied by a directory reports the write failure: an unreadable component
// would leave the package installed without its installer object (KOSD-C-17).
func TestWrite__FailsWhenTheComponentPathCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	componentPath := filepath.Join(dir, artifact.ComponentName)
	if err := os.MkdirAll(componentPath, 0o755); err != nil {
		t.Fatalf("block the component path: %v", err)
	}
	if _, err := artifact.Write(dir); err == nil {
		t.Fatal("Write wrote a component over a directory")
	}
}

// TestBuild__CarriesTheInjectedControllerRuntimeImage pins the packed
// declaration the installation reads: the digest-pinned image the packer was
// given is declared as runtime.image and the observation set names the kernel
// application class, so the installed component can launch the backend and
// receive application triggers (KOSD-C-106, KOSD-C-109).
func TestBuild__CarriesTheInjectedControllerRuntimeImage(t *testing.T) {
	image := "registry.example.test/kos-dashboard-controller@sha256:" +
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	previous := dock.ControllerImage
	dock.ControllerImage = image
	t.Cleanup(func() { dock.ControllerImage = previous })

	_, archive, err := artifact.Build()
	if err != nil {
		t.Fatalf("build the package with a controller image: %v", err)
	}
	read, err := extension.Read(archive)
	if err != nil {
		t.Fatalf("read the archive as the control plane does: %v", err)
	}
	loaded, err := read.Declaration.Load()
	if err != nil {
		t.Fatalf("load the declaration: %v", err)
	}
	if len(loaded.Contributions.Controllers) != 1 {
		t.Fatalf("loaded controllers = %+v, want the entry lifecycle controller", loaded.Contributions.Controllers)
	}
	controller := loaded.Contributions.Controllers[0]
	if controller.Runtime == nil || controller.Runtime.Image != image {
		t.Fatalf("loaded runtime = %+v, want image %s", controller.Runtime, image)
	}
	if !controller.Runtime.HasSharedClassDelete ||
		len(controller.Runtime.SharedClassDelete) != 1 ||
		controller.Runtime.SharedClassDelete[0] != (extension.SharedClassDelete{
			Group: dock.APIGroup, Resource: dock.EntryResource,
		}) {
		t.Fatalf("loaded shared-class delete request = %+v, want the desktop entry class",
			controller.Runtime.SharedClassDelete)
	}
	want := extension.GroupKind{Group: api.Group, Kind: dock.ApplicationKind}
	if len(controller.Observes) != 1 || controller.Observes[0] != want {
		t.Fatalf("loaded observes = %+v, want %+v", controller.Observes, want)
	}
}

// TestBuild__RejectsATagOnlyControllerImage proves the packer refuses an image
// that is not pinned by digest: a tag cannot identify the approved controller
// backend, so no installable artifact may carry it (KOSD-C-106).
func TestBuild__RejectsATagOnlyControllerImage(t *testing.T) {
	previous := dock.ControllerImage
	dock.ControllerImage = "registry.example.test/kos-dashboard-controller:latest"
	t.Cleanup(func() { dock.ControllerImage = previous })

	if _, _, err := artifact.Build(); err == nil {
		t.Fatal("Build packed a controller runtime image that is not pinned by digest")
	}
}

// TestBuild__OmitsTheRuntimeWithoutAControllerImage proves a source-tree
// package declares no runtime, so the control plane reports
// ControllerRuntimeMissing instead of launching an image nobody approved
// (KOSD-C-106, KOSD-C-110).
func TestBuild__OmitsTheRuntimeWithoutAControllerImage(t *testing.T) {
	previous := dock.ControllerImage
	dock.ControllerImage = ""
	t.Cleanup(func() { dock.ControllerImage = previous })

	_, archive, err := artifact.Build()
	if err != nil {
		t.Fatalf("build the package without a controller image: %v", err)
	}
	read, err := extension.Read(archive)
	if err != nil {
		t.Fatalf("read the archive as the control plane does: %v", err)
	}
	loaded, err := read.Declaration.Load()
	if err != nil {
		t.Fatalf("load the declaration: %v", err)
	}
	if len(loaded.Contributions.Controllers) != 1 || loaded.Contributions.Controllers[0].Runtime != nil {
		t.Fatalf("loaded controllers = %+v, want one controller with no runtime", loaded.Contributions.Controllers)
	}
}
