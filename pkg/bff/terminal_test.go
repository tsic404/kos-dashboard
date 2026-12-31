package bff

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTerminalRelayPreservesRequestAndEnvelope(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"POST /api/v1/terminal/sessions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"sessionId":"s-1","targetType":"pod","state":"connecting","token":"terminal-secret"}`))
		},
		"GET /api/v1/terminal/sessions/s-1": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sessionId":"s-1","targetType":"pod","state":"connected"}`))
		},
	}, nil)

	body := `{"extension":"kos-console","targetType":"pod","targetId":"web-0","targetUid":"uid-1","namespace":"default","container":"app"}`
	request, err := http.NewRequest(http.MethodPost, front.URL+"/api/v1/terminal/sessions?trace=1", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Cookie", cookies.Get("Cookie"))
	request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
	request.Header.Set("Origin", "https://console.example.test")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Idempotency-Key", "key-1")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("create terminal session: %v", err)
	}
	payload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s, want the upstream 201", response.StatusCode, payload)
	}
	if string(payload) != `{"sessionId":"s-1","targetType":"pod","state":"connecting","token":"terminal-secret"}` {
		t.Fatalf("create body = %s, want the upstream envelope unchanged", payload)
	}
	if response.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", response.Header.Get("Cache-Control"))
	}
	calls := terminalCalls(fake)
	if len(calls) != 1 {
		t.Fatalf("terminal upstream calls = %d, want 1", len(calls))
	}
	call := calls[0]
	if call.Method != http.MethodPost || call.Path != "/api/v1/terminal/sessions" || call.Query.Get("trace") != "1" {
		t.Fatalf("upstream request = %s %s?%v, want the preserved method, path and query", call.Method, call.Path, call.Query)
	}
	if call.Header.Get("Origin") != "https://console.example.test" {
		t.Fatalf("Origin = %q, want the submitted console origin unchanged", call.Header.Get("Origin"))
	}
	if call.Header.Get("Accept") != "application/json" || call.Header.Get("Idempotency-Key") != "key-1" {
		t.Fatalf("headers = Accept %q Idempotency-Key %q, want both preserved",
			call.Header.Get("Accept"), call.Header.Get("Idempotency-Key"))
	}
	if call.Header.Get("Authorization") != "Bearer session-token" {
		t.Fatalf("Authorization = %q, want the console session credential", call.Header.Get("Authorization"))
	}
	if call.Header.Get("Cookie") != "" {
		t.Fatalf("Cookie = %q, want no console cookie forwarded", call.Header.Get("Cookie"))
	}
	if call.Body != body {
		t.Fatalf("upstream body = %s, want %s", call.Body, body)
	}

	read, err := http.NewRequest(http.MethodGet, front.URL+"/api/v1/terminal/sessions/s-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	read.Header.Set("Cookie", cookies.Get("Cookie"))
	readResponse, err := http.DefaultClient.Do(read)
	if err != nil {
		t.Fatalf("read terminal session: %v", err)
	}
	readPayload, _ := io.ReadAll(readResponse.Body)
	readResponse.Body.Close()
	if readResponse.StatusCode != http.StatusOK || !strings.Contains(string(readPayload), `"state":"connected"`) {
		t.Fatalf("read = %d %s, want the upstream view", readResponse.StatusCode, readPayload)
	}
}

func TestTerminalWriteOriginGate(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"POST /api/v1/terminal/sessions": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"sessionId":"s-1"}`))
		},
		"POST /api/v1/terminal/sessions/s-1/attach": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{}`))
		},
		"POST /api/v1/terminal/sessions/s-1/input": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"sequence":1,"result":"accepted"}`))
		},
		"POST /api/v1/terminal/sessions/s-1/renew": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"sessionId":"s-1","token":"next"}`))
		},
		"DELETE /api/v1/terminal/sessions/s-1": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"sessionId":"s-1","state":"closed"}`))
		},
	}, nil)

	writes := []struct {
		method string
		path   string
		token  string
	}{
		{http.MethodPost, "/api/v1/terminal/sessions", ""},
		{http.MethodPost, "/api/v1/terminal/sessions/s-1/attach", "terminal-token"},
		{http.MethodPost, "/api/v1/terminal/sessions/s-1/input", "terminal-token"},
		{http.MethodPost, "/api/v1/terminal/sessions/s-1/renew", ""},
		{http.MethodDelete, "/api/v1/terminal/sessions/s-1", ""},
	}
	origins := []struct {
		name   string
		value  string
		absent bool
	}{
		{"foreign", "https://evil.example.test", false},
		{"missing", "", true},
		{"opaque", "null", false},
	}
	for _, write := range writes {
		for _, origin := range origins {
			request, err := http.NewRequest(write.method, front.URL+write.path, strings.NewReader(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Cookie", cookies.Get("Cookie"))
			request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
			if write.token != "" {
				request.Header.Set("Authorization", "Bearer "+write.token)
			}
			if !origin.absent {
				request.Header.Set("Origin", origin.value)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatalf("%s %s (%s origin): %v", write.method, write.path, origin.name, err)
			}
			payload, _ := io.ReadAll(response.Body)
			response.Body.Close()
			var envelope struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(payload, &envelope); err != nil {
				t.Fatalf("%s %s (%s origin) body = %s: %v", write.method, write.path, origin.name, payload, err)
			}
			if response.StatusCode != http.StatusForbidden || envelope.Error.Code != terminalForbiddenCode {
				t.Fatalf("%s %s (%s origin) = %d %s, want 403 %s",
					write.method, write.path, origin.name, response.StatusCode, payload, terminalForbiddenCode)
			}
		}
	}
	if len(terminalCalls(fake)) != 0 {
		t.Fatalf("terminal upstream calls = %d, want none for refused origins", len(terminalCalls(fake)))
	}
}

func TestTerminalCredentialBoundary(t *testing.T) {
	front, cookies, fake := signedFront(t, map[string]http.HandlerFunc{
		"POST /api/v1/terminal/sessions": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"sessionId":"s-1","token":"terminal-secret"}`))
		},
		"POST /api/v1/terminal/sessions/s-1/attach": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer terminal-secret" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"terminal_unauthenticated","message":"终端令牌无效","stage":"authorize","sideEffects":"none"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sessionId":"s-1"}`))
		},
		"POST /api/v1/terminal/sessions/s-1/input": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"terminal_session_ended","message":"会话已结束","stage":"connect","sideEffects":"unknown"}}`))
		},
	}, nil)

	// Attach carries its own terminal token and needs no console cookie or CSRF
	// token; the cookie still never reaches the control plane.
	attach, err := http.NewRequest(http.MethodPost, front.URL+"/api/v1/terminal/sessions/s-1/attach", nil)
	if err != nil {
		t.Fatal(err)
	}
	attach.Header.Set("Origin", "https://console.example.test")
	attach.Header.Set("Accept", "application/x-ndjson")
	attach.Header.Set("Authorization", "Bearer terminal-secret")
	attach.Header.Set("Cookie", cookies.Get("Cookie"))
	attachResponse, err := http.DefaultClient.Do(attach)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	attachResponse.Body.Close()
	if attachResponse.StatusCode != http.StatusOK {
		t.Fatalf("attach = %d, want 200", attachResponse.StatusCode)
	}
	calls := terminalCalls(fake)
	if len(calls) < 1 || calls[0].Header.Get("Authorization") != "Bearer terminal-secret" {
		t.Fatalf("attach Authorization = %v, want the terminal token unchanged", calls)
	}
	if calls[0].Header.Get("Cookie") != "" {
		t.Fatalf("attach forwarded a console cookie: %q", calls[0].Header.Get("Cookie"))
	}

	// A rejected terminal token keeps the control plane's 401 envelope.
	refused, err := http.NewRequest(http.MethodPost, front.URL+"/api/v1/terminal/sessions/s-1/attach", nil)
	if err != nil {
		t.Fatal(err)
	}
	refused.Header.Set("Origin", "https://console.example.test")
	refused.Header.Set("Authorization", "Bearer wrong-token")
	refusedResponse, err := http.DefaultClient.Do(refused)
	if err != nil {
		t.Fatalf("refused attach: %v", err)
	}
	refusedPayload, _ := io.ReadAll(refusedResponse.Body)
	refusedResponse.Body.Close()
	if refusedResponse.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(string(refusedPayload), `"code":"terminal_unauthenticated"`) {
		t.Fatalf("refused attach = %d %s, want the upstream 401 envelope", refusedResponse.StatusCode, refusedPayload)
	}

	// A terminal input refusal keeps its status and side-effect classification.
	request, err := http.NewRequest(http.MethodPost, front.URL+"/api/v1/terminal/sessions/s-1/input", strings.NewReader(`{"sequence":1,"data":"bHM="}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", "https://console.example.test")
	request.Header.Set("Authorization", "Bearer terminal-secret")
	inputResponse, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("input: %v", err)
	}
	inputPayload, _ := io.ReadAll(inputResponse.Body)
	inputResponse.Body.Close()
	if inputResponse.StatusCode != http.StatusConflict ||
		!strings.Contains(string(inputPayload), `"code":"terminal_session_ended"`) ||
		!strings.Contains(string(inputPayload), `"sideEffects":"unknown"`) {
		t.Fatalf("input refusal = %d %s, want the upstream 409 envelope", inputResponse.StatusCode, inputPayload)
	}
}

func TestTerminalStreamRelaysFrameByFrame(t *testing.T) {
	firstWritten := make(chan struct{})
	release := make(chan struct{})
	front, _, fake := signedFront(t, map[string]http.HandlerFunc{
		"POST /api/v1/terminal/sessions/s-1/attach": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Accept") != "application/x-ndjson" {
				t.Errorf("upstream Accept = %q, want application/x-ndjson", r.Header.Get("Accept"))
			}
			if r.Header.Get("Authorization") != "Bearer terminal-secret" {
				t.Errorf("upstream Authorization = %q, want the terminal token", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte(`{"type":"state","sessionId":"s-1","view":{"sessionId":"s-1","state":"connected"}}` + "\n"))
			flusher.Flush()
			close(firstWritten)
			<-release
			_, _ = w.Write([]byte(`{"type":"output","sessionId":"s-1","data":"aGVsbG8="}` + "\n"))
			flusher.Flush()
			_, _ = w.Write([]byte(`{"type":"state","sessionId":"s-1","view":{"sessionId":"s-1","state":"closed","reason":"terminal_session_ended"}}` + "\n"))
			flusher.Flush()
		},
	}, nil)

	request, err := http.NewRequest(http.MethodPost, front.URL+"/api/v1/terminal/sessions/s-1/attach?targetType=pod", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", "https://console.example.test")
	request.Header.Set("Accept", "application/x-ndjson")
	request.Header.Set("Authorization", "Bearer terminal-secret")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("attach stream: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("attach = %d, want 200", response.StatusCode)
	}
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("Content-Type = %q, want application/x-ndjson", response.Header.Get("Content-Type"))
	}

	select {
	case <-firstWritten:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream never wrote the first frame")
	}
	reader := bufio.NewReader(response.Body)
	first, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read first frame: %v", err)
	}
	if !strings.Contains(first, `"type":"state"`) || !strings.Contains(first, `"state":"connected"`) {
		t.Fatalf("first frame = %q, want the connected state frame", first)
	}
	// The first frame reached the client while the upstream stream is still
	// open and blocked: the front relays frame by frame, not after the end.
	close(release)
	var rest strings.Builder
	if _, err := io.Copy(&rest, reader); err != nil {
		t.Fatalf("read remaining frames: %v", err)
	}
	if !strings.Contains(rest.String(), `"type":"output"`) || !strings.Contains(rest.String(), `"type":"state"`) ||
		!strings.Contains(rest.String(), `"terminal_session_ended"`) {
		t.Fatalf("remaining frames = %q, want the output and terminal frames", rest.String())
	}
	calls := terminalCalls(fake)
	if len(calls) != 1 || calls[0].Query.Get("targetType") != "pod" {
		t.Fatalf("terminal upstream calls = %+v, want one call preserving the attach query", calls)
	}
}

func TestTerminalBoundedControlAndUnboundedAttach(t *testing.T) {
	boundedRelease := make(chan struct{})
	streamRelease := make(chan struct{})
	firstWritten := make(chan struct{})
	front, cookies, _, server := signedFrontServer(t, map[string]http.HandlerFunc{
		"DELETE /api/v1/terminal/sessions/s-1": func(w http.ResponseWriter, _ *http.Request) {
			<-boundedRelease
		},
		"GET /api/v1/terminal/sessions/s-1": func(w http.ResponseWriter, _ *http.Request) {
			<-boundedRelease
		},
		"POST /api/v1/terminal/sessions/s-1/attach": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer terminal-secret" {
				t.Errorf("upstream Authorization = %q, want the terminal token", r.Header.Get("Authorization"))
			}
			if r.Header.Get("Accept") != "application/x-ndjson" {
				<-boundedRelease
				return
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte(`{"type":"state","sessionId":"s-1","view":{"sessionId":"s-1","state":"connected"}}` + "\n"))
			flusher.Flush()
			close(firstWritten)
			<-streamRelease
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte(`{"type":"output","sessionId":"s-1","data":"aGVsbG8="}` + "\n"))
			flusher.Flush()
		},
	}, nil)
	release := func(ch chan struct{}) {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
	t.Cleanup(func() { release(boundedRelease) })
	t.Cleanup(func() { release(streamRelease) })
	server.client.Timeout = 50 * time.Millisecond

	boundedClient := &http.Client{Timeout: 2 * time.Second}
	bounded := []struct {
		name     string
		method   string
		path     string
		terminal bool
		accept   string
	}{
		{"delete", http.MethodDelete, "/api/v1/terminal/sessions/s-1", false, ""},
		{"delete with ndjson accept", http.MethodDelete, "/api/v1/terminal/sessions/s-1", false, "application/x-ndjson"},
		{"get with ndjson accept", http.MethodGet, "/api/v1/terminal/sessions/s-1", false, "application/x-ndjson"},
		{"legacy json attach", http.MethodPost, "/api/v1/terminal/sessions/s-1/attach?targetType=pod", true, "application/json"},
		{"wildcard attach", http.MethodPost, "/api/v1/terminal/sessions/s-1/attach?targetType=pod", true, "*/*"},
		{"zero quality ndjson attach", http.MethodPost, "/api/v1/terminal/sessions/s-1/attach?targetType=pod", true, "application/x-ndjson;q=0, application/json"},
		{"nan quality attach", http.MethodPost, "/api/v1/terminal/sessions/s-1/attach?targetType=pod", true, "application/x-ndjson; q=NaN"},
		{"quality above one attach", http.MethodPost, "/api/v1/terminal/sessions/s-1/attach?targetType=pod", true, "application/x-ndjson; q=2"},
		{"quality above one decimal attach", http.MethodPost, "/api/v1/terminal/sessions/s-1/attach?targetType=pod", true, "application/x-ndjson; q=1.001"},
		{"quoted comma attach", http.MethodPost, "/api/v1/terminal/sessions/s-1/attach?targetType=pod", true, `text/plain; note=", application/x-ndjson, ignored"`},
	}
	for _, tc := range bounded {
		request, err := http.NewRequest(tc.method, front.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Origin", "https://console.example.test")
		if tc.accept != "" {
			request.Header.Set("Accept", tc.accept)
		}
		if tc.terminal {
			request.Header.Set("Authorization", "Bearer terminal-secret")
		} else {
			request.Header.Set("Cookie", cookies.Get("Cookie"))
			request.Header.Set(csrfHeader, cookies.Get(csrfHeader))
		}
		response, err := boundedClient.Do(request)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		payload, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusBadGateway || !strings.Contains(string(payload), `"code":"internal"`) {
			t.Fatalf("%s = %d %s, want a bounded 502 internal envelope", tc.name, response.StatusCode, payload)
		}
	}

	stream, err := http.NewRequest(http.MethodPost, front.URL+"/api/v1/terminal/sessions/s-1/attach?targetType=pod", nil)
	if err != nil {
		t.Fatal(err)
	}
	stream.Header.Set("Origin", "https://console.example.test")
	stream.Header.Set("Accept", "application/x-ndjson")
	stream.Header.Set("Authorization", "Bearer terminal-secret")
	response, err := http.DefaultClient.Do(stream)
	if err != nil {
		t.Fatalf("attach stream: %v", err)
	}
	defer response.Body.Close()
	select {
	case <-firstWritten:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream never wrote the first frame")
	}
	reader := bufio.NewReader(response.Body)
	if first, err := reader.ReadString('\n'); err != nil || !strings.Contains(first, `"state":"connected"`) {
		t.Fatalf("first frame = %q (%v), want the connected frame", first, err)
	}
	release(streamRelease)
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read remaining stream: %v", err)
	}
	if !strings.Contains(string(rest), `"type":"output"`) {
		t.Fatalf("stream after release = %q, want the long-lived attach to stay unlimited", rest)
	}
}

func TestTerminalAcceptRequiresStandaloneNDJSONMediaItem(t *testing.T) {
	cases := []struct {
		name   string
		values []string
		want   bool
	}{
		{"quoted comma containing ndjson", []string{`text/plain; note=", application/x-ndjson, ignored"`}, false},
		{"quoted ndjson parameter", []string{`text/plain; note="application/x-ndjson"`}, false},
		{"explicit media item", []string{"application/x-ndjson"}, true},
		{"quoted comma inside accepted item", []string{`application/x-ndjson; note="a,b"`}, true},
		{"positive quality beside another item", []string{"text/plain, application/x-ndjson; q=0.5"}, true},
		{"valid upper bound quality", []string{"application/x-ndjson; q=1"}, true},
		{"valid decimal positive quality", []string{"application/x-ndjson; q=0.001"}, true},
		{"valid trailing zero quality", []string{"application/x-ndjson; q=1.000"}, true},
		{"quoted positive quality", []string{`application/x-ndjson; q="0.5"`}, true},
		{"zero quality item", []string{"application/x-ndjson; q=0, application/json"}, false},
		{"quoted zero quality", []string{`application/x-ndjson; q="0"`}, false},
		{"nan quality", []string{"application/x-ndjson; q=NaN"}, false},
		{"quoted nan quality", []string{`application/x-ndjson; q="NaN"`}, false},
		{"quality above one", []string{"application/x-ndjson; q=2"}, false},
		{"quality above one decimal", []string{"application/x-ndjson; q=1.001"}, false},
		{"negative quality", []string{"application/x-ndjson; q=-0.5"}, false},
		{"too many decimal places", []string{"application/x-ndjson; q=0.0001"}, false},
		{"quality without leading zero", []string{"application/x-ndjson; q=.5"}, false},
		{"quality without value", []string{"application/x-ndjson; q"}, false},
		{"wildcard only", []string{"*/*"}, false},
		{"quoted semicolon before explicit item", []string{`text/plain; note="a; q=0, b", application/x-ndjson; q=0.2`}, true},
		{"separate header value", []string{"text/plain", "application/x-ndjson"}, true},
	}
	for _, tc := range cases {
		if got := acceptsNDJSON(tc.values); got != tc.want {
			t.Errorf("%s: acceptsNDJSON(%q) = %v, want %v", tc.name, tc.values, got, tc.want)
		}
	}
}

// terminalCalls keeps the calls that reached the terminal API; the sign-in the
// front performed while setting up a case is not part of the relay evidence.
func terminalCalls(fake *fakeControlPlane) []upstreamCall {
	calls := make([]upstreamCall, 0)
	for _, call := range fake.calls {
		if strings.HasPrefix(call.Path, terminalPathPrefix) {
			calls = append(calls, call)
		}
	}
	return calls
}
