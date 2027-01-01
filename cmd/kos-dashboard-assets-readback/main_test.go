package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRunPrintsHelp(t *testing.T) {
	var output bytes.Buffer
	code := runWith(context.Background(), []string{"-h"}, &output, testLogger(), func(string) (kubernetes.Interface, error) {
		t.Fatal("help must not build a client")
		return nil, nil
	})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(output.String(), "-namespace") {
		t.Fatalf("help output = %q, want flag documentation", output.String())
	}
}

func TestRunRejectsUnknownFlag(t *testing.T) {
	var output bytes.Buffer
	code := runWith(context.Background(), []string{"-unknown"}, &output, testLogger(), func(string) (kubernetes.Interface, error) {
		t.Fatal("invalid flags must not build a client")
		return nil, nil
	})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}

func TestRunReportsNamespaceResolutionFailure(t *testing.T) {
	var output bytes.Buffer
	code := runWith(context.Background(), nil, &output, testLogger(), func(string) (kubernetes.Interface, error) {
		t.Fatal("missing namespace must not build a client")
		return nil, nil
	})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

func TestRunReportsClientBuildFailure(t *testing.T) {
	var output bytes.Buffer
	code := runWith(context.Background(), []string{"-namespace", "kos-system"}, &output, testLogger(), func(string) (kubernetes.Interface, error) {
		return nil, errors.New("cluster credentials unavailable")
	})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

func TestRunStopsCleanlyOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	code := runWith(ctx, []string{"-namespace", "kos-system", "-interval", "1ms"}, &output, testLogger(), func(string) (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil
	})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 on canceled context", code)
	}
}

func TestRunReportsInvalidInterval(t *testing.T) {
	var output bytes.Buffer
	code := runWith(context.Background(), []string{"-namespace", "kos-system", "-interval", "0s"}, &output, testLogger(), func(string) (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil
	})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

func TestResolveNamespace(t *testing.T) {
	directory := t.TempDir()
	namespaceFile := filepath.Join(directory, "namespace")
	if err := os.WriteFile(namespaceFile, []byte("kos-system\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveNamespace("explicit", namespaceFile); err != nil || got != "explicit" {
		t.Fatalf("resolveNamespace(flag) = %q, %v; want explicit", got, err)
	}
	if got, err := resolveNamespace(" ", namespaceFile); err != nil || got != "kos-system" {
		t.Fatalf("resolveNamespace(file) = %q, %v; want kos-system", got, err)
	}
	if _, err := resolveNamespace("", filepath.Join(directory, "missing")); err == nil {
		t.Fatal("resolveNamespace(missing) error = nil, want read error")
	}
	emptyFile := filepath.Join(directory, "empty")
	if err := os.WriteFile(emptyFile, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveNamespace("", emptyFile); err == nil {
		t.Fatal("resolveNamespace(empty) error = nil, want empty error")
	}
}

func TestBuildClientRejectsUnreadableKubeconfig(t *testing.T) {
	if _, err := buildClient(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("buildClient() error = nil, want kubeconfig error")
	}
}
