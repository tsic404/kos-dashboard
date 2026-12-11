package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
