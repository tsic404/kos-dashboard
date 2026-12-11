package bff

import (
	"errors"
	"net/http"

	"github.com/tsic404/kos-dashboard/pkg/desktop"
)

// desktop serves the desktop page DASH-C-52 declares: the entries, the
// installed applications, the browser-local recent list and the notification
// centre. Every server item is read through the control-plane API as the
// caller's session (KOSD-C-12), and the front refuses exactly what that API
// refuses. The entries are the caller's own, so another account's shortcuts
// never reach the page (DASH-C-84).
func (s *Server) desktop(w http.ResponseWriter, r *http.Request) {
	token, ok := s.sessionToken(r)
	if !ok {
		writeFailure(w, http.StatusUnauthorized, "unauthenticated", "会话无效或已过期，请重新登录", "authorize")
		return
	}
	account, ok := s.accountOrRefuse(w, r, token)
	if !ok {
		return
	}
	reader := desktop.New(desktop.Config{
		BaseURL: s.upstream,
		Token:   token,
		HTTP:    s.client,
		Now:     s.now,
		Account: account,
	})
	page, err := reader.Page(r.Context())
	if err != nil {
		s.writeDesktopFailure(w, err, "桌面数据读取失败：")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// writeDesktopFailure answers a refused desktop read: the control plane's own
// envelope travels unchanged, so the page and the resource route refuse the
// same read the same way (KOSD-C-12). A failure without an envelope is this
// front's own transport failure.
func (s *Server) writeDesktopFailure(w http.ResponseWriter, err error, message string) {
	var failure *desktop.Failure
	if errors.As(err, &failure) && len(failure.Body) > 0 {
		writeControlPlaneRefusal(w, failure.Status, failure.Body)
		return
	}
	writeFailure(w, http.StatusBadGateway, "internal", message+err.Error(), "read")
}

// writeControlPlaneRefusal copies one control-plane refusal unchanged, status
// and envelope included, so a caller reads the same answer a direct call gives
// (KOSD-C-12).
func writeControlPlaneRefusal(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
