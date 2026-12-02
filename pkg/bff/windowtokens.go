package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
)

// WindowTokenPath is the control-plane route that mints and ends one window's
// token (KOSD-C-75). The control plane keeps the token table and is the only
// point that judges a token (KOSD-C-86), so the front asks it for the token
// instead of minting one the control plane would refuse.
const WindowTokenPath = "/api/v1/app-tokens"

// refusal is one control-plane refusal of a window token or of its revocation.
// It carries the status the control plane answered so the front can keep the
// failure class the caller would have seen directly (KOSD-C-86).
type refusal struct {
	status int
}

// Error names the upstream refusal.
func (r refusal) Error() string {
	return fmt.Sprintf("the control plane refused the window token call with %d", r.status)
}

// windowTokenCallError marks a failure of the control-plane window token call
// itself, refused or unreachable. The handshake handler answers it with the
// control plane's class rather than reading it as a malformed message.
type windowTokenCallError struct {
	err error
}

// Error names the wrapped failure.
func (e windowTokenCallError) Error() string { return e.err.Error() }

// Unwrap exposes the refusal or transport error underneath.
func (e windowTokenCallError) Unwrap() error { return e.err }

// isWindowTokenCallError reports whether one handshake failure came from the
// control-plane window token call itself rather than from the message or the
// window.
func isWindowTokenCallError(err error) bool {
	var call windowTokenCallError
	return errors.As(err, &call)
}

// sessionIssuer mints a window token as the console session that opened the
// window: the control plane takes the session, reads the declared scope and the
// install instance, and records the binding itself. The front passes only what
// it opened the window with and judges nothing (KOSD-C-85, KOSD-C-86).
type sessionIssuer struct {
	server *Server
	token  string
}

// IssueWindowToken asks the control plane for one window's token.
func (i sessionIssuer) IssueWindowToken(ctx context.Context, request apphost.WindowTokenRequest) (apphost.WindowToken, error) {
	payload, err := json.Marshal(map[string]string{
		"application": request.Application,
		"extension":   request.Extension,
		"windowId":    request.WindowID,
		"origin":      request.Origin,
	})
	if err != nil {
		return apphost.WindowToken{}, fmt.Errorf("bff: encode the window token request: %w", err)
	}
	status, _, answer, err := i.server.callWithToken(ctx, http.MethodPost, WindowTokenPath, payload, i.token)
	if err != nil {
		return apphost.WindowToken{}, windowTokenCallError{err: err}
	}
	if status != http.StatusCreated {
		return apphost.WindowToken{}, windowTokenCallError{err: refusal{status: status}}
	}
	var minted struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expiresAt"`
	}
	if err := decodeJSON(answer, &minted); err != nil || minted.Token == "" || minted.ExpiresAt.IsZero() {
		return apphost.WindowToken{}, errors.New("bff: the control plane's window token answer is unusable")
	}
	return apphost.WindowToken{Value: minted.Token, ExpiresAt: minted.ExpiresAt}, nil
}

// sessionRevoker ends a window's token as the console session that opened it,
// so the control plane applies the same account check the mint did (KOSD-C-75).
type sessionRevoker struct {
	server *Server
	token  string
}

// RevokeWindowToken ends one window's token at the control plane.
func (r sessionRevoker) RevokeWindowToken(ctx context.Context, windowID string) error {
	return r.server.revokeWindowToken(ctx, r.token, windowID)
}

// revokeWindowToken ends one window's token at the control plane, which is what
// closing a window does (KOSD-C-75). A revocation that cannot be recorded is
// reported rather than hidden: the token would otherwise stay usable until its
// deadline.
func (s *Server) revokeWindowToken(ctx context.Context, sessionToken, windowID string) error {
	path := WindowTokenPath + "/" + url.PathEscape(windowID)
	status, _, _, err := s.callWithToken(ctx, http.MethodDelete, path, nil, sessionToken)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return refusal{status: status}
	}
	return nil
}

// writeWindowTokenFailure answers a window token call the control plane refused
// or could not serve. The upstream status decides the class: a session the
// control plane no longer accepts stays unauthenticated, a permission refusal
// stays permission denied, and everything else is the front's own inability to
// complete the call.
func (s *Server) writeWindowTokenFailure(w http.ResponseWriter, err error) {
	var refused refusal
	if errors.As(err, &refused) && refused.status == http.StatusUnauthorized {
		writeFailure(w, http.StatusUnauthorized, "unauthenticated", "会话无效或已过期，请重新登录", "authorize")
		return
	}
	if errors.As(err, &refused) && refused.status == http.StatusForbidden {
		writeFailure(w, http.StatusForbidden, "permission_denied", "控制面拒绝为该窗口签发或结束令牌", "authorize")
		return
	}
	writeFailure(w, http.StatusBadGateway, "internal", "窗口令牌请求失败："+err.Error(), "write")
}
