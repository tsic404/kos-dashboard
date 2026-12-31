package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// hopHeaders are the connection-scoped headers a proxy never forwards.
var hopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	// The body a judge rewrote may differ from the browser's, so its length is
	// never copied; the upstream request carries the length it actually sends.
	"Content-Length",
}

// proxy forwards one control-plane request. The upstream answer is copied
// unchanged, status and error envelope included, so a read through the front
// equals the same read made directly (KOSD-C-12).
func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions && r.Header.Get("Origin") != "" {
		// A window's cross-origin preflight is answered here: it needs no
		// session and no token, and it authorises no request by itself
		// (KOSD-C-87).
		s.preflight(w, r)
		return
	}
	if isTerminalPath(r.URL.Path) {
		// The terminal surface is served from the console origin and front
		// (DASH-C-87): its own origin and credential judges decide before
		// any application token could take it for a window read.
		s.proxyTerminal(w, r)
		return
	}
	if token, submitted := applicationToken(r); submitted {
		s.proxyApplication(w, r, token)
		return
	}
	if !isSafeMethod(r.Method) && !s.csrfOK(r) {
		writeFailure(w, http.StatusForbidden, "permission_denied", "缺少或错误的 CSRF 令牌", "authorize")
		return
	}
	token, ok := s.sessionToken(r)
	if !ok {
		writeFailure(w, http.StatusUnauthorized, "unauthenticated", "会话无效或已过期，请重新登录", "authorize")
		return
	}
	body, ok := s.judgePreferenceWrite(w, r, r.Body)
	if !ok {
		return
	}
	body, ok = s.judgeShortcutWrite(w, r, token, body)
	if !ok {
		return
	}
	request, err := s.upstreamRequest(r.Context(), r.Method, r.URL.Path, r.URL.RawQuery, body, token)
	if err != nil {
		writeFailure(w, http.StatusBadGateway, "internal", "控制面请求无法构造", "read")
		return
	}
	copyHeaders(request.Header, r.Header)
	request.Header.Del("Cookie")
	request.Header.Del("Authorization")
	request.Header.Set("Authorization", "Bearer "+token)

	response, err := s.client.Do(request)
	if err != nil {
		writeFailure(w, http.StatusBadGateway, "internal", "控制面不可达："+err.Error(), "read")
		return
	}
	defer response.Body.Close()
	if isSafeMethod(r.Method) {
		// A browser that reloaded holds the session cookie but may have lost
		// the double-submit token; a read hands it a fresh one.
		s.ensureCSRF(w, r)
	}
	copyHeaders(w.Header(), response.Header)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

// proxyApplication forwards one read a window submitted with its application
// token (DASH-C-75, KOSD-C-86). The front requires no console session, replaces
// nothing and judges no scope: the token and the request source reach the
// control plane exactly as the window sent them, and the control plane decides
// the scope, the role and the failure class. The front adds only the exact
// cross-origin permission the token's own application declared (KOSD-C-87).
func (s *Server) proxyApplication(w http.ResponseWriter, r *http.Request, token string) {
	origin := requestOrigin(r)
	if !s.permittedOrigin(token, origin) {
		writeFailure(w, http.StatusForbidden, "permission_denied", "请求来源不是该应用声明的入口 origin", "authorize")
		return
	}
	request, err := s.upstreamRequest(r.Context(), r.Method, r.URL.Path, r.URL.RawQuery, r.Body, "")
	if err != nil {
		allowOrigin(w.Header(), origin)
		writeFailure(w, http.StatusBadGateway, "internal", "控制面请求无法构造", "read")
		return
	}
	copyHeaders(request.Header, r.Header)
	// The console cookie never travels with a window read: the token is the one
	// identity, and a cookie must not widen it (KOSD-C-86).
	request.Header.Del("Cookie")
	request.Header.Set("Authorization", "Bearer "+token)

	response, err := s.client.Do(request)
	if err != nil {
		allowOrigin(w.Header(), origin)
		writeFailure(w, http.StatusBadGateway, "internal", "控制面不可达："+err.Error(), "read")
		return
	}
	defer response.Body.Close()
	copyHeaders(w.Header(), response.Header)
	allowOrigin(w.Header(), origin)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

// upstreamRequest builds one call to the control plane.
func (s *Server) upstreamRequest(ctx context.Context, method, path, query string, body io.Reader, token string) (*http.Request, error) {
	target := *s.upstream
	target.Path = singleJoiningSlash(s.upstream.Path, path)
	target.RawQuery = query
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	return request, nil
}

// call performs one buffered upstream call and returns its status, content type
// and body. It is the shape the session routes need, where the front rewrites
// the payload.
func (s *Server) call(ctx context.Context, method, path string, body []byte) (int, string, []byte, error) {
	return s.callWithToken(ctx, method, path, body, "")
}

// callWithToken performs one buffered upstream call as one session.
func (s *Server) callWithToken(ctx context.Context, method, path string, body []byte, token string) (int, string, []byte, error) {
	status, header, payload, err := s.callWithTokenResponse(ctx, method, path, body, token)
	if err != nil {
		return 0, "", nil, err
	}
	return status, header.Get("Content-Type"), payload, nil
}

// callWithTokenResponse performs one buffered upstream call and keeps the
// response headers, so the session routes can relay kosd's Set-Cookie headers
// unchanged (DASH-C-89).
func (s *Server) callWithTokenResponse(ctx context.Context, method, path string, body []byte, token string) (int, http.Header, []byte, error) {
	request, err := s.upstreamRequest(ctx, method, path, "", bytes.NewReader(body), token)
	if err != nil {
		return 0, nil, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		return 0, nil, nil, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
	if err != nil {
		return 0, nil, nil, err
	}
	return response.StatusCode, response.Header.Clone(), payload, nil
}

// copyHeaders copies one header set, leaving out the connection-scoped ones.
func copyHeaders(target, source http.Header) {
	for _, name := range hopHeaders {
		target.Del(name)
	}
	for name, values := range source {
		if isHopHeader(name) {
			continue
		}
		for _, value := range values {
			target.Add(name, value)
		}
	}
}

// isHopHeader reports a connection-scoped header name.
func isHopHeader(name string) bool {
	for _, hop := range hopHeaders {
		if strings.EqualFold(hop, name) {
			return true
		}
	}
	return false
}

// isSafeMethod reports whether a method leaves the control plane unchanged, so
// it needs no CSRF token.
func isSafeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// singleJoiningSlash joins two URL paths with exactly one slash.
func singleJoiningSlash(left, right string) string {
	leftSlash := strings.HasSuffix(left, "/")
	rightSlash := strings.HasPrefix(right, "/")
	switch {
	case leftSlash && rightSlash:
		return left + right[1:]
	case !leftSlash && !rightSlash:
		return left + "/" + right
	default:
		return left + right
	}
}

// decodeJSON decodes one JSON body.
func decodeJSON(payload []byte, target any) error {
	return json.Unmarshal(payload, target)
}

// judgePreferenceWrite validates a write to this product's own preference
// domains before it reaches the control plane, so a value the desktop cannot
// read back never lands in the account's store (DASH-C-27). A body of another
// route is forwarded untouched.
func (s *Server) judgePreferenceWrite(w http.ResponseWriter, r *http.Request, submitted io.Reader) (io.Reader, bool) {
	if r.Method != http.MethodPut {
		return submitted, true
	}
	domain, key, matched := productPreferencePath(r.URL.Path)
	if !matched {
		return submitted, true
	}
	body, err := io.ReadAll(io.LimitReader(submitted, maxBodyBytes))
	if err != nil {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "偏好值无法读取", "validate")
		return nil, false
	}
	var request struct {
		Value string `json:"value"`
	}
	if err := decodeJSON(body, &request); err != nil {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "偏好请求体不是合法 JSON", "validate")
		return nil, false
	}
	if key == dock.PreferenceWindowLayout {
		// The layout judge compares against the account's stored value, so it
		// reads the domain as the caller's session itself (DASH-C-27).
		token, ok := s.sessionToken(r)
		if !ok {
			writeFailure(w, http.StatusUnauthorized, "unauthenticated", "会话无效或已过期，请重新登录", "authorize")
			return nil, false
		}
		if !s.judgeWindowLayoutWrite(w, r, token, domain, request.Value) {
			return nil, false
		}
		return bytes.NewReader(body), true
	}
	if err := validateProductPreference(key, request.Value); err != nil {
		writeFailure(w, http.StatusBadRequest, "invalid_request", err.Error(), "validate")
		return nil, false
	}
	return bytes.NewReader(body), true
}

// productPreferencePath names the domain and key of one write to this product's
// preference domains. A path outside them matches nothing.
func productPreferencePath(path string) (domain, key string, matched bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "preferences" {
		return "", "", false
	}
	if parts[3] != dock.Identifier {
		return "", "", false
	}
	return parts[3], parts[4], true
}

// validateProductPreference judges one value against its key's declaration.
func validateProductPreference(key, value string) error {
	switch key {
	case dock.PreferenceLayout:
		_, err := dock.ParseDockLayout(value)
		return err
	case dock.PreferenceLauncherLayout:
		_, err := dock.ParseLauncherLayout(value)
		return err
	default:
		// Keys this product declares without a value schema carry opaque
		// values; the control plane already refuses undeclared keys.
		return nil
	}
}
