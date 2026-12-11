package bff

import (
	"net/http"

	"github.com/tsic404/kos-dashboard/pkg/desktop"
)

// The shortcut route is this product's read end for the desktop entry class
// (DASH-C-84). Writes stay on the control plane's resource API and are judged
// on their way out (see judgeShortcutWrite); the browser never names an account.
const (
	// shortcutNamespace names the instance's namespace query parameter.
	shortcutNamespace = "namespace"
	// shortcutApplication names the instance's application query parameter.
	shortcutApplication = "application"
)

// listShortcuts answers the signed-in account's own entries for one instance.
// No own entry is an empty collection; a source that cannot be read is a
// failure, never an empty collection (DASH-C-84).
func (s *Server) listShortcuts(w http.ResponseWriter, r *http.Request) {
	token, ok := s.sessionOrRefuse(w, r)
	if !ok {
		return
	}
	account, ok := s.accountOrRefuse(w, r, token)
	if !ok {
		return
	}
	instance, ok := shortcutInstance(w, r)
	if !ok {
		return
	}
	read, err := s.shortcutClient(token, account).Own(r.Context(), instance)
	if err != nil {
		s.writeDesktopFailure(w, err, "快捷方式读取失败：")
		return
	}
	writeJSON(w, http.StatusOK, read)
}

// shortcutClient builds the reader and writer for one session.
func (s *Server) shortcutClient(token, account string) *desktop.Client {
	return desktop.New(desktop.Config{
		BaseURL: s.upstream,
		Token:   token,
		HTTP:    s.client,
		Now:     s.now,
		Account: account,
	})
}

// shortcutInstance reads the instance a request names.
func shortcutInstance(w http.ResponseWriter, r *http.Request) (desktop.Instance, bool) {
	query := r.URL.Query()
	instance := desktop.Instance{
		Namespace:   query.Get(shortcutNamespace),
		Application: query.Get(shortcutApplication),
	}
	if instance.Namespace == "" || instance.Application == "" {
		writeFailure(w, http.StatusBadRequest, "invalid_request",
			"快捷方式请求必须指明实例的命名空间与应用", "validate")
		return desktop.Instance{}, false
	}
	return instance, true
}
