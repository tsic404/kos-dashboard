package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsic404/kosd/pkg/extension"

	"github.com/tsic404/kos-dashboard/internal/artifact"
	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// TestMain re-enters the real command under KOSD_PACKAGE_UNDER_TEST so the
// tests can drive main's argument handling and output writing without running
// the test body again. Without the marker the ordinary tests run.
func TestMain(m *testing.M) {
	if os.Getenv("KOSD_PACKAGE_UNDER_TEST") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestMain__WritesThePackageIntoTheOutputDirectory re-enters the command with
// -output naming a temporary directory: main parses the argument, builds the
// package and writes the archive, its digest sidecar and the system component
// object under it (KOSD-C-17).
func TestMain__WritesThePackageIntoTheOutputDirectory(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	dir := t.TempDir()
	command := exec.Command(executable, "-output", dir)
	command.Env = append(os.Environ(), "KOSD_PACKAGE_UNDER_TEST=1")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run the command: %v\nstderr: %s", err, stderr.String())
	}

	wantArchive := filepath.Join(dir, "kos-dashboard-"+dock.Version+".tar.gz")
	if _, err := os.Stat(wantArchive); err != nil {
		t.Fatalf("the archive was not written: %v", err)
	}
	wantDigest := wantArchive + artifact.DigestSuffix
	if _, err := os.Stat(wantDigest); err != nil {
		t.Fatalf("the digest sidecar was not written: %v", err)
	}
	wantComponent := filepath.Join(dir, artifact.ComponentName)
	if _, err := os.Stat(wantComponent); err != nil {
		t.Fatalf("the system component was not written: %v", err)
	}
	if !strings.Contains(stderr.String(), "warning: no -controller-image") {
		t.Fatalf("stderr = %q, want the missing controller image warning", stderr.String())
	}

	// The command prints the archive, the digest and the component on the lines
	// a release applies in order.
	lines := bytes.Split(bytes.TrimSpace(stdout.Bytes()), []byte("\n"))
	if len(lines) != 3 ||
		string(lines[0]) != wantArchive ||
		string(lines[1]) != wantDigest ||
		string(lines[2]) != wantComponent {
		t.Fatalf("stdout = %q, want the archive, digest and component paths", stdout.String())
	}
}

// TestMain__WritesAPackageDeclaringTheInjectedControllerImage re-enters the
// command with -controller-image: the packed declaration carries the
// digest-pinned runtime image the installation launches (KOSD-C-106).
func TestMain__WritesAPackageDeclaringTheInjectedControllerImage(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	image := "registry.example.test/kos-dashboard-controller@sha256:" +
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	dir := t.TempDir()
	command := exec.Command(executable, "-output", dir, "-controller-image", image)
	command.Env = append(os.Environ(), "KOSD_PACKAGE_UNDER_TEST=1")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run the command: %v\nstderr: %s", err, stderr.String())
	}
	archive, err := os.ReadFile(filepath.Join(dir, artifact.ArchiveName()))
	if err != nil {
		t.Fatalf("read the packed archive: %v", err)
	}
	read, err := extension.Read(archive)
	if err != nil {
		t.Fatalf("read the packed archive as the control plane does: %v", err)
	}
	loaded, err := read.Declaration.Load()
	if err != nil {
		t.Fatalf("load the packed declaration: %v", err)
	}
	if len(loaded.Contributions.Controllers) != 1 ||
		loaded.Contributions.Controllers[0].Runtime == nil ||
		loaded.Contributions.Controllers[0].Runtime.Image != image {
		t.Fatalf("loaded controllers = %+v, want runtime image %s", loaded.Contributions.Controllers, image)
	}
	runtime := loaded.Contributions.Controllers[0].Runtime
	if !runtime.HasSharedClassDelete ||
		len(runtime.SharedClassDelete) != 1 ||
		runtime.SharedClassDelete[0] != (extension.SharedClassDelete{
			Group: dock.APIGroup, Resource: dock.EntryResource,
		}) {
		t.Fatalf("loaded shared-class delete request = %+v, want the desktop entry class",
			runtime.SharedClassDelete)
	}
}

// TestMain__RefusesATagOnlyControllerImage proves the command fails instead
// of writing a package whose runtime image is not pinned by digest
// (KOSD-C-106).
func TestMain__RefusesATagOnlyControllerImage(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	dir := t.TempDir()
	command := exec.Command(executable, "-output", dir,
		"-controller-image", "registry.example.test/kos-dashboard-controller:latest")
	command.Env = append(os.Environ(), "KOSD_PACKAGE_UNDER_TEST=1")
	if err := command.Run(); err == nil {
		t.Fatal("the command packed a controller runtime image that is not pinned by digest")
	}
	if _, err := os.Stat(filepath.Join(dir, artifact.ArchiveName())); err == nil {
		t.Fatal("a rejected package left an installable archive behind")
	}
}
