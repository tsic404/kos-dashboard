// The browser half of a window-application case runs beside its Go half: the
// same Go test starts the real front, then hands its address and signed-in
// session to the Node process that loads the shell modules. The Node assertions
// therefore read the front's own window session, signed asset answers and
// permission state rather than a stub's.
package appwindow

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/tsic404/kos-dashboard/tests/acceptance/front"
)

// RunShell runs one case's browser half against the running front. dir is the
// case directory (its shell.test.js sits there); consoleOrigin is the origin
// the console is framed from, and clock is the endpoint that moves the front's
// clock, when the case exposes one. data carries what the browser half needs
// beyond the front's address and session.
func RunShell(t *testing.T, dir string, desktop *front.Front, consoleOrigin, clock string, data map[string]any) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatalf("the browser half of %s needs node: %v", dir, err)
	}
	if consoleOrigin == "" {
		consoleOrigin = desktop.Server.URL
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("locate the browser half of %s", dir)
	}
	caseDir := filepath.Join(filepath.Dir(filepath.Dir(file)), dir)
	config := map[string]any{
		"front":         desktop.Server.URL,
		"consoleOrigin": consoleOrigin,
		"cookie":        desktop.Cookies.Get("Cookie"),
		"csrf":          desktop.Cookies.Get("X-CSRF-Token"),
		"now":           desktop.Clock.Now().UTC().Format(time.RFC3339),
		"clock":         clock,
		"data":          data,
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("encode the browser half's configuration: %v", err)
	}
	command := exec.Command("node", "--test", "shell.test.js")
	command.Dir = caseDir
	command.Env = append(os.Environ(), "KOSD_SHELL_CONFIG="+string(raw))
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("the browser half of %s failed: %v\n%s", dir, err, output)
	}
	RequireBrowserCaseRan(t, output)
}

// RequireBrowserCaseRan fails when the Node runner ran no assertion. The runner
// exits zero on a file whose only test is skipped, so exit status alone cannot
// tell a passing case from a case that never ran.
func RequireBrowserCaseRan(t *testing.T, output []byte) {
	t.Helper()
	counts := map[string]int{}
	for _, match := range nodeSummary.FindAllStringSubmatch(string(output), -1) {
		value, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}
		counts[match[1]] = value
	}
	if counts["pass"] == 0 || counts["fail"] != 0 || counts["skipped"] != 0 {
		t.Fatalf("the browser half reported %d passed, %d failed, %d skipped; want a passed case and no skipped one:\n%s",
			counts["pass"], counts["fail"], counts["skipped"], output)
	}
}

// nodeSummary matches the test runner's own count lines.
var nodeSummary = regexp.MustCompile(`(?m)^(?:ℹ |# )?(pass|fail|skipped) (\d+)$`)

// ClockServer exposes the front's clock to a browser half that advances it
// between steps instead of waiting out the judgement window.
func ClockServer(t *testing.T, desktop *front.Front) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/advance" {
			http.NotFound(w, r)
			return
		}
		seconds, err := strconv.Atoi(r.URL.Query().Get("seconds"))
		if err != nil || seconds <= 0 {
			http.Error(w, "seconds must be a positive integer", http.StatusBadRequest)
			return
		}
		desktop.Clock.Advance(time.Duration(seconds) * time.Second)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	return server
}
