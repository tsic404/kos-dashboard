package bff

import (
	"io"
	"net/http"
	"strings"
)

// The frozen KOSD-C-132 public routes for anonymous legacy removal. The BFF
// forwards them unchanged to kosd's KOSD-C-104 trusted entry (DASH-C-88).
const (
	legacyRemovalSelectionsPath = "/api/v1/desktop-entries/legacy-removal/selections:read"
	legacyRemovalExchangePath   = "/api/v1/desktop-entries/legacy-removal/handles:exchange"
	legacyRemovalRequestsPath   = "/api/v1/desktop-entries/legacy-removal/requests"
	legacyRemovalRequestPrefix  = "/api/v1/desktop-entries/legacy-removal/requests/"
	// consoleSessionCookieName is the original kosd-issued session cookie
	// (KOSD-C-136). These routes carry it untouched and never the BFF's sealed
	// cookie, an Authorization header or a replacement bearer (DASH-C-89).
	consoleSessionCookieName = "__Host-kos_console_session"
)

// forwardLegacyRemoval relays one legacy-removal request to kosd's trusted
// entry exactly as the browser sent it (DASH-C-88, DASH-C-89). The BFF judges
// no session, CSRF token, origin or body: it forwards only the original console
// cookie, the Origin header, the Content-Type and the body, and mirrors the
// trusted entry's status, body, Allow and Cache-Control.
func (s *Server) forwardLegacyRemoval(w http.ResponseWriter, r *http.Request) {
	request, err := s.upstreamRequest(r.Context(), r.Method, r.URL.Path, r.URL.RawQuery, r.Body, "")
	if err != nil {
		writeLegacyRemovalFailure(w, r.URL.Path, "控制面请求无法构造")
		return
	}
	if values := r.Header.Values("Content-Type"); len(values) > 0 {
		request.Header["Content-Type"] = append([]string(nil), values...)
	}
	if values := r.Header.Values("Origin"); len(values) > 0 {
		request.Header["Origin"] = append([]string(nil), values...)
	}
	if cookie := consoleSessionCookie(r.Header.Values("Cookie")); cookie != "" {
		request.Header.Set("Cookie", cookie)
	}

	response, err := s.client.Do(request)
	if err != nil {
		writeLegacyRemovalFailure(w, r.URL.Path, "控制面不可达："+err.Error())
		return
	}
	defer response.Body.Close()
	// The middleware pre-sets no-store for /api/; a forwarded route must mirror
	// the trusted entry's own Cache-Control (and Allow), whether present or not.
	w.Header().Del("Cache-Control")
	w.Header().Del("Allow")
	copyHeaders(w.Header(), response.Header)
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

// legacyRemovalFailure is the KOSD-C-135 error envelope BFF-local failures on
// these four routes must also use, so the desktop reads one shape whether the
// trusted entry or its transport answered.
type legacyRemovalFailure struct {
	Code               string `json:"code"`
	Message            string `json:"message"`
	Stage              string `json:"stage"`
	ObjectRef          any    `json:"objectRef"`
	Retryable          bool   `json:"retryable"`
	RequiresUserAction bool   `json:"requires_user_action"`
	SideEffects        string `json:"sideEffects"`
}

// writeLegacyRemovalFailure answers a BFF-local transport or request-build
// failure. Exchange and submit may have reached the trusted entry, so their
// side effects stay unknown; select and result carry none (KOSD-C-135).
func writeLegacyRemovalFailure(w http.ResponseWriter, path, message string) {
	stage, sideEffects := legacyRemovalFailureTarget(path)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusBadGateway, map[string]any{"error": legacyRemovalFailure{
		Code:               "internal",
		Message:            message,
		Stage:              stage,
		ObjectRef:          nil,
		Retryable:          true,
		RequiresUserAction: false,
		SideEffects:        sideEffects,
	}})
}

// legacyRemovalFailureTarget maps one frozen public route to its KOSD-C-135
// stage and transport-failure side-effect classification.
func legacyRemovalFailureTarget(path string) (stage, sideEffects string) {
	switch {
	case path == legacyRemovalSelectionsPath:
		return "select", "none"
	case path == legacyRemovalExchangePath:
		return "exchange", "unknown"
	case path == legacyRemovalRequestsPath:
		return "submit", "unknown"
	case strings.HasPrefix(path, legacyRemovalRequestPrefix):
		return "result", "none"
	default:
		return "result", "none"
	}
}

// consoleSessionCookie keeps every raw __Host-kos_console_session occurrence
// from the inbound Cookie headers, preserving duplicates, order and values, and
// drops every other cookie (DASH-C-89). An absent cookie stays absent.
func consoleSessionCookie(headers []string) string {
	kept := make([]string, 0, 1)
	for _, header := range headers {
		for _, part := range strings.Split(header, ";") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			name, _, ok := strings.Cut(trimmed, "=")
			if ok && name == consoleSessionCookieName {
				kept = append(kept, trimmed)
			}
		}
	}
	return strings.Join(kept, "; ")
}
