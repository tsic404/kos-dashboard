package bff

import (
	"bufio"
	"io"
	"net/http"
	"strings"
)

const (
	// terminalPathPrefix names the terminal session surface (KOSD-C-90). It is
	// served by the same console origin and front as the rest of the API
	// (DASH-C-87), so it never falls through the application-token path.
	terminalPathPrefix = "/api/v1/terminal/"
	// terminalForbiddenCode is the refusal a terminal write gets when its
	// source is not the console origin (DASH-C-87).
	terminalForbiddenCode = "terminal_forbidden"
)

// isTerminalPath reports whether one path belongs to the terminal API.
func isTerminalPath(path string) bool {
	return strings.HasPrefix(path, terminalPathPrefix) || path == strings.TrimSuffix(terminalPathPrefix, "/")
}

// terminalOrigin names the console origin a terminal write must come from.
// The configured origin is authoritative; without one the request's own host
// and scheme name the console this front is serving.
func (s *Server) terminalOrigin(r *http.Request) string {
	if console := strings.TrimSpace(s.validation.ConsoleOrigin); console != "" {
		return console
	}
	if s.consoleHost == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); forwarded != "" {
		scheme = strings.ToLower(forwarded)
	}
	return scheme + "://" + s.consoleHost
}

// proxyTerminal relays one terminal request to the control plane
// (DASH-C-87, KOSD-C-90). The front keeps the method, path, query, current
// credential, Origin, Accept and Idempotency-Key, and writes the upstream
// status and envelope back unchanged.
func (s *Server) proxyTerminal(w http.ResponseWriter, r *http.Request) {
	unsafe := !isSafeMethod(r.Method)
	if unsafe {
		// A terminal write is only accepted from the actual console origin: a
		// foreign, missing or opaque origin gains no permission and reaches no
		// control plane, and the submitted origin is never rewritten
		// (DASH-C-87).
		origin := requestOrigin(r)
		if origin == "" || !sameOrigins(origin, s.terminalOrigin(r)) {
			writeFailure(w, http.StatusForbidden, terminalForbiddenCode, "终端请求来源不是控制台 origin", "authorize")
			return
		}
	}
	// A terminal token is the only credential of attach and input: the front
	// forwards it unchanged, carries no console cookie, and lets the control
	// plane judge it (KOSD-C-91).
	if token, submitted := applicationToken(r); submitted {
		s.relayTerminal(w, r, token)
		return
	}
	if unsafe && !s.csrfOK(r) {
		writeFailure(w, http.StatusForbidden, "permission_denied", "缺少或错误的 CSRF 令牌", "authorize")
		return
	}
	token, ok := s.sessionToken(r)
	if !ok {
		writeFailure(w, http.StatusUnauthorized, "unauthenticated", "会话无效或已过期，请重新登录", "authorize")
		return
	}
	s.relayTerminal(w, r, token)
}

// relayTerminal forwards one terminal request and its response. NDJSON frames
// are written and flushed one line at a time, so the terminal output does not
// wait for the response to end (DASH-C-87).
func (s *Server) relayTerminal(w http.ResponseWriter, r *http.Request, token string) {
	request, err := s.upstreamRequest(r.Context(), r.Method, r.URL.Path, r.URL.RawQuery, r.Body, "")
	if err != nil {
		writeFailure(w, http.StatusBadGateway, "internal", "控制面请求无法构造", "read")
		return
	}
	copyHeaders(request.Header, r.Header)
	// The console cookie never travels with a terminal request: the console
	// session or the terminal token is the one credential (DASH-C-87,
	// KOSD-C-91).
	request.Header.Del("Cookie")
	request.Header.Set("Authorization", "Bearer "+token)
	// Only the native NDJSON attach stream stays unlimited; every other
	// terminal control request is bounded so a stalled control plane can never
	// hang the shell past its timeout.
	client := s.streamClient
	if !terminalStreamRequest(r) {
		client = s.client
	}
	response, err := client.Do(request)
	if err != nil {
		writeFailure(w, http.StatusBadGateway, "internal", "控制面不可达："+err.Error(), "read")
		return
	}
	defer response.Body.Close()
	copyHeaders(w.Header(), response.Header)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Type"))), "application/x-ndjson") {
		relayTerminalFrames(w, response.Body)
		return
	}
	_, _ = io.Copy(w, response.Body)
}

// terminalStreamRequest reports whether one request asks for the terminal
// realtime NDJSON stream: only a POST attach whose Accept explicitly accepts
// application/x-ndjson negotiates the stream. A legacy JSON attach and every
// ordinary control request keep the bounded client.
func terminalStreamRequest(r *http.Request) bool {
	if r.Method != http.MethodPost || !isTerminalAttachPath(r.URL.EscapedPath()) {
		return false
	}
	return acceptsNDJSON(r.Header.Values("Accept"))
}

// isTerminalAttachPath matches POST /api/v1/terminal/sessions/{sessionId}/attach.
func isTerminalAttachPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/terminal/sessions/")
	if !ok {
		return false
	}
	sessionID, tail, found := strings.Cut(rest, "/")
	return found && sessionID != "" && tail == "attach"
}

// acceptsNDJSON reports whether an Accept header explicitly accepts
// application/x-ndjson with a positive quality; wildcards only select the
// legacy JSON mode (KOSD-C-90).
func acceptsNDJSON(values []string) bool {
	for _, value := range values {
		for _, item := range splitMediaField(value, ',') {
			parts := splitMediaField(item, ';')
			if !strings.EqualFold(strings.TrimSpace(parts[0]), "application/x-ndjson") {
				continue
			}
			if mediaItemAccepted(parts[1:]) {
				return true
			}
		}
	}
	return false
}

// splitMediaField splits an Accept media list or one media item's parameters
// at top-level separators. Quoted parameter values may contain commas and
// semicolons without starting a new media item or parameter.
func splitMediaField(value string, separator byte) []string {
	parts := make([]string, 0)
	start := 0
	quoted := false
	escaped := false
	for index := 0; index < len(value); index++ {
		char := value[index]
		if quoted {
			if escaped {
				escaped = false
				continue
			}
			switch char {
			case '\\':
				escaped = true
			case '"':
				quoted = false
			}
			continue
		}
		switch char {
		case '"':
			quoted = true
		case separator:
			parts = append(parts, value[start:index])
			start = index + 1
		}
	}
	return append(parts, value[start:])
}

func mediaItemAccepted(params []string) bool {
	for _, param := range params {
		name, value, found := strings.Cut(param, "=")
		if !strings.EqualFold(strings.TrimSpace(name), "q") {
			continue
		}
		if !found {
			return false
		}
		valid, positive := parseQuality(value)
		if !valid || !positive {
			return false
		}
	}
	return true
}

// parseQuality parses an RFC 9110 §12.4.2 qvalue:
// ( "0" [ "." 0*3DIGIT ] ) / ( "1" [ "." 0*3("0") ] ).
func parseQuality(value string) (valid bool, positive bool) {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	if len(value) == 0 || (value[0] != '0' && value[0] != '1') {
		return false, false
	}
	digits := ""
	if len(value) > 1 {
		if value[1] != '.' {
			return false, false
		}
		digits = value[2:]
		if len(digits) > 3 {
			return false, false
		}
		for index := 0; index < len(digits); index++ {
			if digits[index] < '0' || digits[index] > '9' {
				return false, false
			}
		}
	}
	if value[0] == '1' {
		for index := 0; index < len(digits); index++ {
			if digits[index] != '0' {
				return false, false
			}
		}
		return true, true
	}
	for index := 0; index < len(digits); index++ {
		if digits[index] != '0' {
			return true, true
		}
	}
	return true, false
}

// relayTerminalFrames copies an NDJSON stream frame by frame, flushing each
// complete line as soon as the control plane writes it.
func relayTerminalFrames(w http.ResponseWriter, body io.Reader) {
	flusher, canFlush := w.(http.Flusher)
	reader := bufio.NewReader(body)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, writeErr := w.Write(line); writeErr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
