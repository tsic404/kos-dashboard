package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// TestPreferenceWritesAreJudgedBeforeStoring checks that the front refuses a
// dock or launcher value the desktop could not read back, so a value the
// product cannot honour never reaches the account's store (DASH-C-27).
func TestPreferenceWritesAreJudgedBeforeStoring(t *testing.T) {
	_, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/login": loginHandlers()["POST /api/v1/auth/login"],
		"PUT /api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceLayout: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
		"PUT /api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceLauncherLayout: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	front := newFront(t, upstream)
	response, _ := do(t, front, http.MethodPost, "/api/v1/auth/login", "", strings.NewReader(`{"username":"alice","password":"secret"}`))
	cookies := sessionCookie + "=" + cookieValue(response, sessionCookie) + "; " + csrfCookie + "=" + cookieValue(response, csrfCookie)
	csrf := cookieValue(response, csrfCookie)

	put := func(path, value string) int {
		t.Helper()
		request, err := http.NewRequest(http.MethodPut, front.URL+path, strings.NewReader(`{"value":`+value+`}`))
		if err != nil {
			t.Fatalf("build the write: %v", err)
		}
		request.Header.Set("Cookie", cookies)
		request.Header.Set(csrfHeader, csrf)
		request.Header.Set("Content-Type", "application/json")
		answer, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		defer answer.Body.Close()
		return answer.StatusCode
	}

	dockPath := "/api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceLayout
	if status := put(dockPath, `"{\"schemaVersion\":1,\"position\":\"top\",\"autoHide\":false,\"pinned\":[]}"`); status != http.StatusBadRequest {
		t.Fatalf("invalid dock layout = %d, want %d", status, http.StatusBadRequest)
	}
	if status := put(dockPath, `"{\"schemaVersion\":1,\"position\":\"left\",\"autoHide\":true,\"pinned\":[\"files\"]}"`); status != http.StatusNoContent {
		t.Fatalf("valid dock layout = %d, want %d", status, http.StatusNoContent)
	}

	launcherPath := "/api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceLauncherLayout
	if status := put(launcherPath, `"{\"schemaVersion\":1,\"sort\":\"chaos\",\"categories\":[]}"`); status != http.StatusBadRequest {
		t.Fatalf("invalid launcher layout = %d, want %d", status, http.StatusBadRequest)
	}
}

// appContribution renders one installed application for the registry read.
func appContribution(id, name string) map[string]any {
	return map[string]any{
		"extension": id + "-ext", "component": id, "phase": "Ready", "digest": "sha256:abc",
		"manifest": map[string]any{
			"id": id, "name": name, "version": "1.0.0",
			"icon":  "https://" + id + ".apps.example.test/icon.svg",
			"entry": "https://" + id + ".apps.example.test/index.html",
			"window": map[string]any{
				"width": 800, "height": 600, "minWidth": 320, "minHeight": 240,
				"resizable": true, "mode": "single", "defaultState": "normal",
			},
			"permissions": []string{},
		},
	}
}

// TestDockAndLauncherReadTheAccountLayout checks that both surfaces answer the
// stored layout, default it when the account wrote none, and order the installed
// applications by the pins (DASH-C-27, DASH-C-30).
func TestDockAndLauncherReadTheAccountLayout(t *testing.T) {
	_, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/login": loginHandlers()["POST /api/v1/auth/login"],
		"GET /api/v1/preferences/" + dock.Identifier: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"extension":"kos-dashboard","items":{"layout":"{\"schemaVersion\":1,\"position\":\"left\",\"autoHide\":true,\"pinned\":[\"notes\"]}"}}`))
		},
		"GET /api/v1/apps": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []any{appContribution("files", "文件"), appContribution("notes", "笔记")},
			})
		},
	})
	front := newFront(t, upstream)
	response, _ := do(t, front, http.MethodPost, "/api/v1/auth/login", "", strings.NewReader(`{"username":"alice","password":"secret"}`))
	cookies := sessionCookie + "=" + cookieValue(response, sessionCookie)

	dockRead, body := do(t, front, http.MethodGet, "/api/v1/dock", cookies, nil)
	if dockRead.StatusCode != http.StatusOK {
		t.Fatalf("read the dock = %d %v", dockRead.StatusCode, body)
	}
	if body["position"] != "left" || body["autoHide"] != true || body["isStored"] != true {
		t.Fatalf("dock = %v, want the stored layout", body)
	}
	applications, _ := body["applications"].([]any)
	if len(applications) != 2 || applications[0] != "notes" || applications[1] != "files" {
		t.Fatalf("dock applications = %v, want the pinned application first", applications)
	}

	launcherRead, body := do(t, front, http.MethodGet, "/api/v1/launcher", cookies, nil)
	if launcherRead.StatusCode != http.StatusOK {
		t.Fatalf("read the launcher = %d %v", launcherRead.StatusCode, body)
	}
	if body["sort"] != dock.LauncherSortName || body["isStored"] != false {
		t.Fatalf("launcher = %v, want the default layout without a stored value", body)
	}
}

// TestPreferences__KeepOrderAcrossBrowsersAndStayOutOfClusterObjects checks
// DASH-TC-14: two browser sessions of one account read the same dock order and
// stored layout, and a preference write reaches only the preference route, so
// no entry or application object is written.
func TestPreferences__KeepOrderAcrossBrowsersAndStayOutOfClusterObjects(t *testing.T) {
	fake, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/login": loginHandlers()["POST /api/v1/auth/login"],
		"GET /api/v1/preferences/" + dock.Identifier: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"extension":"kos-dashboard","items":{"layout":"{\"schemaVersion\":1,\"position\":\"left\",\"autoHide\":true,\"pinned\":[\"notes\"]}"}}`))
		},
		"GET /api/v1/apps": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []any{appContribution("files", "文件"), appContribution("notes", "笔记")},
			})
		},
		"PUT /api/v1/preferences/" + dock.Identifier + "/" + dock.PreferenceLayout: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	front := newFront(t, upstream)

	readDock := func(cookie string) map[string]any {
		t.Helper()
		response, body := do(t, front, http.MethodGet, "/api/v1/dock", cookie, nil)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("dock read = %d %v", response.StatusCode, body)
		}
		return body
	}
	for _, browser := range []string{"first browser", "second browser"} {
		cookie, _ := signInWithCSRF(t, front)
		body := readDock(cookie)
		if body["position"] != "left" || body["autoHide"] != true || body["isStored"] != true {
			t.Fatalf("%s dock = %v, want the stored layout", browser, body)
		}
		applications, _ := body["applications"].([]any)
		if len(applications) != 2 || applications[0] != "notes" || applications[1] != "files" {
			t.Fatalf("%s dock applications = %v, want the pinned order", browser, applications)
		}
	}

	cookie, csrf := signInWithCSRF(t, front)
	request, err := http.NewRequest(http.MethodPut,
		front.URL+"/api/v1/preferences/"+dock.Identifier+"/"+dock.PreferenceLayout,
		strings.NewReader(`{"value":"{\"schemaVersion\":1,\"position\":\"right\",\"autoHide\":false,\"pinned\":[]}"}`))
	if err != nil {
		t.Fatalf("build the preference write: %v", err)
	}
	request.Header.Set("Cookie", cookie)
	request.Header.Set(csrfHeader, csrf)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("write the preference: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("preference write = %d, want %d", response.StatusCode, http.StatusNoContent)
	}
	for _, call := range fake.calls {
		if call.Method == http.MethodGet {
			continue
		}
		if call.Path == "/api/v1/auth/login" ||
			call.Path == "/api/v1/preferences/"+dock.Identifier+"/"+dock.PreferenceLayout {
			continue
		}
		t.Fatalf("preference traffic wrote %s %s", call.Method, call.Path)
	}
}

// TestPreferencesAfterReinstall__ReadRetainedOrDefault checks DASH-TC-15 at the
// front boundary: a preference domain that survived a reinstall is read back,
// a domain deleted with the uninstall answers the default with isStored false,
// and neither read writes a cluster object.
func TestPreferencesAfterReinstall__ReadRetainedOrDefault(t *testing.T) {
	read := func(t *testing.T, items string) map[string]any {
		t.Helper()
		fake, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
			"POST /api/v1/auth/login": loginHandlers()["POST /api/v1/auth/login"],
			"GET /api/v1/preferences/" + dock.Identifier: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"extension":"kos-dashboard","items":` + items + `}`))
			},
			"GET /api/v1/apps": func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"items":[]}`))
			},
		})
		front := newFront(t, upstream)
		cookie, _ := signInWithCSRF(t, front)
		response, body := do(t, front, http.MethodGet, "/api/v1/dock", cookie, nil)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("dock read = %d %v", response.StatusCode, body)
		}
		for _, call := range fake.calls {
			if call.Method != http.MethodGet && call.Path != "/api/v1/auth/login" {
				t.Fatalf("preference read wrote %s %s", call.Method, call.Path)
			}
		}
		return body
	}

	retained := read(t, `{"layout":"{\"schemaVersion\":1,\"position\":\"left\",\"autoHide\":true,\"pinned\":[\"notes\"]}"}`)
	if retained["position"] != "left" || retained["isStored"] != true {
		t.Fatalf("retained dock = %v, want the stored layout", retained)
	}
	deleted := read(t, `{}`)
	if deleted["position"] != "bottom" || deleted["isStored"] != false {
		t.Fatalf("deleted dock = %v, want the default layout", deleted)
	}
}

// signInWithCSRF signs one browser in and returns its session and CSRF cookies
// plus the double-submit token, so a case can read and write as that browser.
func signInWithCSRF(t *testing.T, front *httptest.Server) (string, string) {
	t.Helper()
	response, body := do(t, front, http.MethodPost, "/api/v1/auth/login", "", strings.NewReader(`{"username":"alice","password":"secret"}`))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login = %d %v", response.StatusCode, body)
	}
	pairs := make([]string, 0, 2)
	csrf := ""
	for _, cookie := range response.Cookies() {
		pairs = append(pairs, cookie.Name+"="+cookie.Value)
		if cookie.Name == csrfCookie {
			csrf = cookie.Value
		}
	}
	return strings.Join(pairs, "; "), csrf
}
