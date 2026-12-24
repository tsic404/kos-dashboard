package bff

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// sendFrontRequest performs one request to the front with repeated headers
// preserved, returning the raw response and body.
func sendFrontRequest(t *testing.T, front *httptest.Server, method, path, body string, headers http.Header) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, front.URL+path, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return response, payload
}

func TestLegacyRemoval__ForwardsTheFourPublicRoutesUnchanged(t *testing.T) {
	consoleCookie := "alice-console-token"
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{"selections read", http.MethodPost, legacyRemovalSelectionsPath, `{}`, http.StatusOK},
		{"handle exchange", http.MethodPost, legacyRemovalExchangePath, `{"selectionToken":"selection-token"}`, http.StatusOK},
		{"submit removal", http.MethodPost, legacyRemovalRequestsPath, `{"legacyRemovalHandle":"handle","requestId":"R_1"}`, http.StatusAccepted},
		{"read result", http.MethodGet, legacyRemovalRequestPrefix + "R_1", "", http.StatusOK},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			answer := `{"requestId":"R_1","resultPath":"/api/v1/desktop-entries/legacy-removal/requests/R_1","observedAt":"2026-12-24T00:00:00Z","state":"accepted"}`
			fake, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
				test.method + " " + test.path: func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Cache-Control", "no-store")
					w.WriteHeader(test.status)
					_, _ = w.Write([]byte(answer))
				},
			})
			front := newFront(t, upstream)

			headers := http.Header{}
			headers.Set("Cookie", "theme=dark; "+consoleSessionCookieName+"="+consoleCookie+"; "+sessionCookie+"=sealed; locale=zh")
			headers.Set("Origin", "https://console.example.test")
			headers.Set("Authorization", "Bearer browser-token")
			headers.Set("X-CSRF-Token", "wrong")
			if test.body != "" {
				headers.Set("Content-Type", "application/json")
			}
			response, payload := sendFrontRequest(t, front, test.method, test.path, test.body, headers)

			call := lastCall(fake, test.method+" "+test.path)
			if call.Method == "" {
				t.Fatalf("upstream received no %s %s", test.method, test.path)
			}
			if call.Path != test.path || call.Body != test.body {
				t.Fatalf("upstream request = %s %s body %q, want %s %q", call.Method, call.Path, call.Body, test.path, test.body)
			}
			if got := call.Header.Values("Cookie"); len(got) != 1 || got[0] != consoleSessionCookieName+"="+consoleCookie {
				t.Fatalf("upstream Cookie = %v, want only the original console cookie", got)
			}
			if got := call.Header.Values("Authorization"); len(got) != 0 {
				t.Fatalf("upstream Authorization = %v, want none", got)
			}
			if got := call.Header.Values("Origin"); len(got) != 1 || got[0] != "https://console.example.test" {
				t.Fatalf("upstream Origin = %v, want the browser's value unchanged", got)
			}
			if test.body != "" && call.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("upstream Content-Type = %q, want application/json", call.Header.Get("Content-Type"))
			}

			if response.StatusCode != test.status {
				t.Fatalf("front status = %d, want %d", response.StatusCode, test.status)
			}
			if string(payload) != answer {
				t.Fatalf("front body = %q, want %q", payload, answer)
			}
			if got := response.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("front Cache-Control = %q, want no-store", got)
			}
		})
	}
}

func TestLegacyRemoval__ForwardsForeignMissingAndDuplicateSessionState(t *testing.T) {
	answer := `{"error":{"code":"legacy_removal_forbidden","message":"来源不允许","stage":"select","objectRef":null,"retryable":false,"requires_user_action":true,"sideEffects":"none"}}`
	fake, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST " + legacyRemovalSelectionsPath: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(answer))
		},
	})
	front := newFront(t, upstream)

	cases := []struct {
		name          string
		cookies       []string
		origin        []string
		authorization string
		wantCookie    string
		wantOrigin    []string
	}{
		{
			name:       "duplicate console cookies are preserved, not merged",
			cookies:    []string{"theme=dark; " + consoleSessionCookieName + "=first; " + consoleSessionCookieName + "=first; locale=zh"},
			origin:     []string{"https://console.example.test"},
			wantCookie: consoleSessionCookieName + "=first; " + consoleSessionCookieName + "=first",
			wantOrigin: []string{"https://console.example.test"},
		},
		{
			name:       "duplicate console cookies across headers stay in order",
			cookies:    []string{"theme=dark; " + consoleSessionCookieName + "=one", "locale=zh; " + consoleSessionCookieName + "=two"},
			origin:     []string{"https://console.example.test"},
			wantCookie: consoleSessionCookieName + "=one; " + consoleSessionCookieName + "=two",
			wantOrigin: []string{"https://console.example.test"},
		},
		{
			name:       "foreign origin reaches the trusted entry",
			cookies:    []string{consoleSessionCookieName + "=valid"},
			origin:     []string{"https://evil.example"},
			wantCookie: consoleSessionCookieName + "=valid",
			wantOrigin: []string{"https://evil.example"},
		},
		{
			name:       "missing origin stays missing",
			cookies:    []string{consoleSessionCookieName + "=valid"},
			wantCookie: consoleSessionCookieName + "=valid",
		},
		{
			name:       "literal null origin stays null",
			cookies:    []string{consoleSessionCookieName + "=valid"},
			origin:     []string{"null"},
			wantCookie: consoleSessionCookieName + "=valid",
			wantOrigin: []string{"null"},
		},
		{
			name:          "old BFF session and bearer do not substitute for the console cookie",
			cookies:       []string{sessionCookie + "=sealed"},
			origin:        []string{"https://console.example.test"},
			authorization: "Bearer old-token",
			wantOrigin:    []string{"https://console.example.test"},
		},
		{
			name:       "other cookies alone stay absent",
			cookies:    []string{"theme=dark; locale=zh"},
			origin:     []string{"https://console.example.test"},
			wantOrigin: []string{"https://console.example.test"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			headers := http.Header{}
			for _, cookie := range test.cookies {
				headers.Add("Cookie", cookie)
			}
			for _, origin := range test.origin {
				headers.Add("Origin", origin)
			}
			if test.authorization != "" {
				headers.Set("Authorization", test.authorization)
			}
			headers.Set("Content-Type", "application/json")

			response, payload := sendFrontRequest(t, front, http.MethodPost, legacyRemovalSelectionsPath, `{}`, headers)
			if response.StatusCode != http.StatusForbidden {
				t.Fatalf("front status = %d, want the trusted entry's 403", response.StatusCode)
			}
			if string(payload) != answer {
				t.Fatalf("front body = %q, want the trusted entry's error envelope", payload)
			}
			if got := response.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("front Cache-Control = %q, want no-store", got)
			}

			call := lastCall(fake, "POST "+legacyRemovalSelectionsPath)
			if call.Method == "" {
				t.Fatal("the trusted entry received no request")
			}
			if test.wantCookie == "" {
				if got := call.Header.Values("Cookie"); len(got) != 0 {
					t.Fatalf("upstream Cookie = %v, want none", got)
				}
			} else if got := call.Header.Values("Cookie"); len(got) != 1 || got[0] != test.wantCookie {
				t.Fatalf("upstream Cookie = %v, want %q", got, test.wantCookie)
			}
			if got := call.Header.Values("Origin"); len(got) != len(test.wantOrigin) {
				t.Fatalf("upstream Origin = %v, want %v", got, test.wantOrigin)
			} else {
				for index := range got {
					if got[index] != test.wantOrigin[index] {
						t.Fatalf("upstream Origin = %v, want %v", got, test.wantOrigin)
					}
				}
			}
			if got := call.Header.Values("Authorization"); len(got) != 0 {
				t.Fatalf("upstream Authorization = %v, want none", got)
			}
		})
	}
}

func TestLegacyRemoval__MirrorsMethodNotAllowedAndAllow(t *testing.T) {
	answer := `{"error":{"code":"method_not_allowed","message":"method","stage":"validate","objectRef":null,"retryable":false,"requires_user_action":true,"sideEffects":"none"}}`
	fake, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"GET " + legacyRemovalSelectionsPath: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(answer))
		},
	})
	front := newFront(t, upstream)

	response, payload := sendFrontRequest(t, front, http.MethodGet, legacyRemovalSelectionsPath, "", nil)
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("front status = %d, want %d", response.StatusCode, http.StatusMethodNotAllowed)
	}
	if got := response.Header.Get("Allow"); got != http.MethodPost {
		t.Fatalf("front Allow = %q, want %s", got, http.MethodPost)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("front Cache-Control = %q, want no-store", got)
	}
	if string(payload) != answer {
		t.Fatalf("front body = %q, want %q", payload, answer)
	}
	if call := lastCall(fake, "GET "+legacyRemovalSelectionsPath); call.Method == "" {
		t.Fatal("the wrong method did not reach the trusted entry")
	}
}

func TestLegacyRemoval__MirrorsCutoverPendingWithoutAnEmptySelection(t *testing.T) {
	answer := `{"error":{"code":"desktop_entry_cutover_pending","message":"切换门未通过","stage":"select","objectRef":null,"retryable":true,"requires_user_action":false,"sideEffects":"none"}}`
	fake, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST " + legacyRemovalSelectionsPath: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(answer))
		},
	})
	front := newFront(t, upstream)

	headers := http.Header{}
	headers.Set("Cookie", consoleSessionCookieName+"=valid")
	headers.Set("Origin", "https://console.example.test")
	headers.Set("Content-Type", "application/json")
	response, payload := sendFrontRequest(t, front, http.MethodPost, legacyRemovalSelectionsPath, `{}`, headers)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("front status = %d, want 503", response.StatusCode)
	}
	if string(payload) != answer {
		t.Fatalf("front body = %q, want the trusted entry's 503 envelope", payload)
	}
	if strings.Contains(string(payload), "selections") {
		t.Fatalf("front body = %q, want no empty selection conversion", payload)
	}
	if call := lastCall(fake, "POST "+legacyRemovalSelectionsPath); call.Method == "" {
		t.Fatal("the request did not reach the trusted entry")
	}
}

func TestLegacyRemoval__NormalProxyStillUsesBearerAndNoCookie(t *testing.T) {
	fake, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/login": loginHandlers()["POST /api/v1/auth/login"],
		"GET /api/v1/resources/Application": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[]}`))
		},
	})
	front := newFront(t, upstream)
	cookies := signIn(t, front)

	headers := http.Header{}
	headers.Set("Cookie", cookies.Get("Cookie")+"; "+consoleSessionCookieName+"=console-value")
	response, _ := sendFrontRequest(t, front, http.MethodGet, "/api/v1/resources/Application", "", headers)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("normal proxy status = %d, want 200", response.StatusCode)
	}
	call := lastCall(fake, "GET /api/v1/resources/Application")
	if got := call.Header.Get("Authorization"); got != "Bearer session-token" {
		t.Fatalf("normal proxy Authorization = %q, want the session bearer", got)
	}
	if got := call.Header.Values("Cookie"); len(got) != 0 {
		t.Fatalf("normal proxy Cookie = %v, want none", got)
	}
}

func TestLogin__RelaysTheConsoleSessionCookieUnchanged(t *testing.T) {
	const issued = consoleSessionCookieName + "=issued-value; Path=/; Secure; HttpOnly; SameSite=Strict"
	_, upstream := newFakeControlPlane(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/login": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Add("Set-Cookie", issued)
			w.Header().Add("Set-Cookie", "unrelated=browser-value; Path=/")
			_, _ = w.Write([]byte(`{"token":"session-token","username":"alice","role":"Owner","mustChangePassword":false}`))
		},
	})
	front := newFront(t, upstream)

	response, body := do(t, front, http.MethodPost, "/api/v1/auth/login", "", strings.NewReader(`{"username":"alice","password":"secret"}`))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login = %d %v", response.StatusCode, body)
	}
	if _, found := body["token"]; found {
		t.Fatalf("login answer carries the token: %v", body)
	}
	var relayed []string
	for _, value := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(value, consoleSessionCookieName+"=") {
			relayed = append(relayed, value)
		}
	}
	if len(relayed) != 1 || relayed[0] != issued {
		t.Fatalf("relayed console Set-Cookie = %v, want the exact issued header", relayed)
	}
	for _, value := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(value, "unrelated=") {
			t.Fatalf("login relayed an unrelated cookie: %q", value)
		}
	}
	if cookieValue(response, sessionCookie) == "" {
		t.Fatal("login did not establish the BFF session cookie")
	}
}

func TestLogout__RelaysTheConsoleCookieClearingHeader(t *testing.T) {
	const clearing = consoleSessionCookieName + "=; Path=/; Secure; HttpOnly; SameSite=Strict; Max-Age=0"
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"POST /api/v1/auth/logout": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Add("Set-Cookie", clearing)
			w.WriteHeader(http.StatusNoContent)
		},
	}, nil)

	request, err := http.NewRequest(http.MethodPost, front.URL+"/api/v1/auth/logout", nil)
	if err != nil {
		t.Fatalf("build logout: %v", err)
	}
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d, want 204", response.StatusCode)
	}
	if got := lastCall(fake, "POST /api/v1/auth/logout").Header.Get("Authorization"); got != "Bearer session-token" {
		t.Fatalf("upstream logout authorization = %q, want the session bearer", got)
	}
	var relayed []string
	for _, value := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(value, consoleSessionCookieName+"=") {
			relayed = append(relayed, value)
		}
	}
	if len(relayed) != 1 || relayed[0] != clearing {
		t.Fatalf("relayed clearing Set-Cookie = %v, want the exact clearing header", relayed)
	}
	var clearedBFF bool
	for _, cookie := range response.Cookies() {
		if cookie.Name == sessionCookie && cookie.MaxAge < 0 {
			clearedBFF = true
		}
	}
	if !clearedBFF {
		t.Fatal("logout did not clear the BFF session cookie")
	}
}

func TestConsoleSessionCookie__KeepsOnlyExactOccurrences(t *testing.T) {
	cases := []struct {
		name    string
		headers []string
		want    string
	}{
		{"absent", nil, ""},
		{"other cookies only", []string{"theme=dark; locale=zh"}, ""},
		{"malformed no equals", []string{consoleSessionCookieName}, ""},
		{"single", []string{"theme=dark; " + consoleSessionCookieName + "=value; locale=zh"}, consoleSessionCookieName + "=value"},
		{"duplicates and order", []string{"theme=dark; " + consoleSessionCookieName + "=one; " + consoleSessionCookieName + "=two", consoleSessionCookieName + "=three"}, consoleSessionCookieName + "=one; " + consoleSessionCookieName + "=two; " + consoleSessionCookieName + "=three"},
		{"empty value kept", []string{consoleSessionCookieName + "="}, consoleSessionCookieName + "="},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := consoleSessionCookie(test.headers); got != test.want {
				t.Fatalf("consoleSessionCookie(%v) = %q, want %q", test.headers, got, test.want)
			}
		})
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection reset by peer")
}

func failingFront(t *testing.T, upstream string) *httptest.Server {
	t.Helper()
	base, err := url.Parse(upstream)
	if err != nil {
		t.Fatalf("parse the upstream URL: %v", err)
	}
	server, err := New(Config{
		Upstream: base,
		HTTP:     &http.Client{Transport: failingTransport{}},
	})
	if err != nil {
		t.Fatalf("build the front: %v", err)
	}
	front := httptest.NewServer(server.Handler())
	t.Cleanup(front.Close)
	return front
}

func assertLegacyRemovalFailure(t *testing.T, status int, header http.Header, payload []byte, stage, sideEffects string) {
	t.Helper()
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", status)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("decode failure envelope %q: %v", payload, err)
	}
	failure, ok := decoded["error"].(map[string]any)
	if !ok {
		t.Fatalf("body = %s, want an error envelope", payload)
	}
	for _, key := range []string{
		"code", "message", "stage", "objectRef", "retryable", "requires_user_action", "sideEffects",
	} {
		if _, present := failure[key]; !present {
			t.Fatalf("error envelope misses %q: %s", key, payload)
		}
	}
	if failure["code"] != "internal" {
		t.Fatalf("error code = %v, want internal", failure["code"])
	}
	if failure["stage"] != stage {
		t.Fatalf("error stage = %v, want %s", failure["stage"], stage)
	}
	if failure["objectRef"] != nil {
		t.Fatalf("error objectRef = %v, want null", failure["objectRef"])
	}
	if failure["retryable"] != true {
		t.Fatalf("error retryable = %v, want true", failure["retryable"])
	}
	if failure["requires_user_action"] != false {
		t.Fatalf("error requires_user_action = %v, want false", failure["requires_user_action"])
	}
	if failure["sideEffects"] != sideEffects {
		t.Fatalf("error sideEffects = %v, want %s", failure["sideEffects"], sideEffects)
	}
}

func TestLegacyRemoval__TransportFailuresUseThePublicErrorEnvelope(t *testing.T) {
	cases := []struct {
		name        string
		method      string
		path        string
		body        string
		stage       string
		sideEffects string
	}{
		{"selections", http.MethodPost, legacyRemovalSelectionsPath, `{}`, "select", "none"},
		{"exchange", http.MethodPost, legacyRemovalExchangePath, `{"selectionToken":"token"}`, "exchange", "unknown"},
		{"submit", http.MethodPost, legacyRemovalRequestsPath, `{"legacyRemovalHandle":"handle","requestId":"R1"}`, "submit", "unknown"},
		{"result", http.MethodGet, legacyRemovalRequestPrefix + "R1", "", "result", "none"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			front := failingFront(t, "http://127.0.0.1:1")

			headers := http.Header{}
			headers.Set("Cookie", consoleSessionCookieName+"=valid")
			headers.Set("Origin", "https://console.example.test")
			if test.body != "" {
				headers.Set("Content-Type", "application/json")
			}
			response, payload := sendFrontRequest(t, front, test.method, test.path, test.body, headers)
			assertLegacyRemovalFailure(t, response.StatusCode, response.Header, payload, test.stage, test.sideEffects)
		})
	}
}

func TestLegacyRemoval__ConstructionFailuresUseThePublicErrorEnvelope(t *testing.T) {
	base, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatalf("parse upstream: %v", err)
	}
	server, err := New(Config{Upstream: base})
	if err != nil {
		t.Fatalf("build front: %v", err)
	}
	cases := []struct {
		name        string
		path        string
		stage       string
		sideEffects string
	}{
		{"selections", legacyRemovalSelectionsPath, "select", "none"},
		{"exchange", legacyRemovalExchangePath, "exchange", "unknown"},
		{"submit", legacyRemovalRequestsPath, "submit", "unknown"},
		{"result", legacyRemovalRequestPrefix + "R1", "result", "none"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(`{}`))
			request.Method = "BAD METHOD"
			recorder := httptest.NewRecorder()
			server.forwardLegacyRemoval(recorder, request)
			assertLegacyRemovalFailure(t, recorder.Code, recorder.Header(), recorder.Body.Bytes(), test.stage, test.sideEffects)
		})
	}
}
