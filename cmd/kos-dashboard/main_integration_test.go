//go:build integration

// The CLI smoke test re-enters the real process and serves the front on a
// loopback port. It proves the binary's startup and serving path end to end, so
// it belongs to the integration selection rather than the unit suites.
package main

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// freePort returns a loopback port that is not bound. The listener is closed
// before the address is returned, so the process under test can take it.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	address := listener.Addr().(*net.TCPAddr)
	if err := listener.Close(); err != nil {
		t.Fatalf("release the port: %v", err)
	}
	return address.Port
}

// selfCommand builds the command that re-enters this test binary so main and
// run serve on a free loopback port without reaching a control plane.
func selfCommand(t *testing.T) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	command := exec.Command(executable)
	command.Env = append(os.Environ(), "KOSD_MAIN_UNDER_TEST=1")
	command.Stdout = new(bytes.Buffer)
	command.Stderr = new(bytes.Buffer)
	t.Cleanup(func() {
		if command.Process != nil && command.ProcessState == nil {
			_ = command.Process.Kill()
		}
		_ = command.Wait()
	})
	return command
}

// TestMain__ServesOnTheConfiguredAddress re-enters the real command: main parses
// the flags, seals a session key and serves the front on the given loopback
// port, which a request to the desktop page reaches (KOSD-C-22).
func TestMain__ServesOnTheConfiguredAddress(t *testing.T) {
	port := freePort(t)
	command := selfCommand(t)
	assets := t.TempDir()
	command.Args = []string{command.Path,
		"-address", "127.0.0.1:" + strconv.Itoa(port),
		"-console-origin", "https://console.example.test",
		"-app-assets-root", assets,
	}
	if err := command.Start(); err != nil {
		t.Fatalf("start the command: %v", err)
	}
	address := "http://127.0.0.1:" + strconv.Itoa(port)
	client := &http.Client{Timeout: 2 * time.Second}

	var reachable bool
	deadline := time.Now().Add(5 * time.Second)
	for !reachable && time.Now().Before(deadline) {
		response, err := client.Get(address)
		if err == nil {
			reachable = true
			body := new(bytes.Buffer)
			_, _ = body.ReadFrom(response.Body)
			_ = response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("desktop page = %d %s, want %d",
					response.StatusCode, body.String(), http.StatusOK)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !reachable {
		t.Fatalf("the command did not serve on %s", address)
	}
}
