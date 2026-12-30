package bff

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/tsic404/kosd/api"
	"github.com/tsic404/kosd/pkg/reference"

	"github.com/tsic404/kos-dashboard/pkg/desktop"
	"github.com/tsic404/kos-dashboard/pkg/dock"
)

// entryWritePath names the desktop entry a control-plane write targets: the
// class's collection for a create, one entry's identity for a write to it.
func entryWritePath(path string) (name string, collection, matched bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 4 && len(parts) != 5 {
		return "", false, false
	}
	if parts[0] != "api" || parts[1] != "v1" || parts[2] != "resources" || parts[3] != dock.EntryKind {
		return "", false, false
	}
	if len(parts) == 4 {
		return "", true, true
	}
	return parts[4], false, true
}

// judgeShortcutWrite applies the desktop entry class's user-write rules before
// one write leaves the front (DASH-C-82, KOSD-C-104): the entry's owner is the
// session account and never a value the browser sends, a create pins only an
// instance the session can see, an existing entry may only be changed or
// removed by the account that owns it, and the write carries the exact version
// the caller was shown (KOSD-C-12).
func (s *Server) judgeShortcutWrite(w http.ResponseWriter, r *http.Request, token string, body io.Reader) (io.Reader, bool) {
	if isSafeMethod(r.Method) {
		return body, true
	}
	if setRequestPath(r.URL.Path) {
		return s.judgeEntrySet(w, r, body)
	}
	name, collection, matched := entryWritePath(r.URL.Path)
	if !matched {
		return body, true
	}
	// The route's kind is not the class: another extension may serve the same
	// kind in its own group. Only this product's own class gets the dashboard
	// rules; the other class travels as submitted, with no dashboard read and
	// no owner rewrite.
	body, ours, ok := entryClassOf(w, r, body)
	if !ok {
		return nil, false
	}
	if !ours {
		return body, true
	}
	account, ok := s.accountOrRefuse(w, r, token)
	if !ok {
		return nil, false
	}
	client := s.shortcutClient(token, account)
	switch {
	case collection && r.Method == http.MethodPost:
		return s.judgeEntryCreate(w, r, client, account, body)
	case !collection && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
		return s.judgeEntryWrite(w, r, client, account, name, body)
	default:
		return body, true
	}
}

// entryClassOf reports whether one addressed write names this product's entry
// class, resolving the API version the way the control plane does: the body for
// a create or update, the query for a delete. An absent version cannot be told
// apart from this class, so it keeps the dashboard rules rather than losing
// them.
func entryClassOf(w http.ResponseWriter, r *http.Request, submitted io.Reader) (io.Reader, bool, bool) {
	body := submitted
	apiVersion := ""
	switch r.Method {
	case http.MethodPost, http.MethodPut:
		raw, ok := readBounded(w, submitted, "桌面条目请求体")
		if !ok {
			return nil, false, false
		}
		body = bytes.NewReader(raw)
		// Match the control plane's own reading exactly: it decodes the body
		// into a map and reads the `apiVersion` key as a string. A struct
		// decode would accept other spellings of the key, and a body the two
		// sides read differently could slip past the guard.
		object := map[string]any{}
		if err := decodeJSON(raw, &object); err == nil && object != nil {
			if value, isString := object["apiVersion"].(string); isString {
				apiVersion = value
			}
		}
	case http.MethodDelete:
		apiVersion = r.URL.Query().Get("apiVersion")
	}
	if apiVersion == "" {
		return body, true, true
	}
	return body, apiVersionGroup(apiVersion) == dock.APIGroup, true
}

// readBounded reads one body within the front's bound; an oversized body is
// refused rather than truncated, so a judgement never runs on part of a
// request.
func readBounded(w http.ResponseWriter, submitted io.Reader, what string) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(submitted, maxBodyBytes+1))
	if err != nil {
		writeFailure(w, http.StatusBadRequest, "invalid_request", what+"无法读取", "validate")
		return nil, false
	}
	if len(body) > maxBodyBytes {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "请求体超过 1 MiB", "validate")
		return nil, false
	}
	return body, true
}

// setRequestPath reports a supported collection write: the plan and apply
// requests carry a desired object set rather than one addressed object.
func setRequestPath(path string) bool {
	switch strings.Trim(path, "/") {
	case "api/v1/plan-requests", "api/v1/apply-requests":
		return true
	default:
		return false
	}
}

// judgeEntrySet refuses a desired set that carries a desktop entry. The set
// path has no per-object ownership or target judgement, so letting the class
// through would be a way around DASH-C-82; a set of other classes is forwarded
// untouched. The entry class is only writable through the addressed routes.
func (s *Server) judgeEntrySet(w http.ResponseWriter, r *http.Request, submitted io.Reader) (io.Reader, bool) {
	body, ok := readBounded(w, submitted, "请求体")
	if !ok {
		return nil, false
	}
	request := struct {
		Objects []map[string]any `json:"objects"`
	}{}
	if err := decodeJSON(body, &request); err != nil {
		// A set the front cannot read is a set it cannot judge: refusing it is
		// safer than forwarding a class the decision never saw.
		writeFailure(w, http.StatusBadRequest, "invalid_request", "请求体不是合法的对象集合", "validate")
		return nil, false
	}
	for _, object := range request.Objects {
		if !entryObject(object) {
			continue
		}
		writeFailure(w, http.StatusForbidden, "permission_denied",
			"桌面条目只支持单对象写入，请改用 /api/v1/resources/DesktopEntry 的寻址路由", "authorize")
		return nil, false
	}
	return bytes.NewReader(body), true
}

// entryObject reports whether one desired object names the desktop entry class:
// the API group and kind together, so another extension's same-named kind stays
// its own. A class named like an entry without an API version cannot be told
// apart, so it is treated as the entry class.
func entryObject(object map[string]any) bool {
	kind, _ := object["kind"].(string)
	if kind != dock.EntryKind {
		return false
	}
	apiVersion, _ := object["apiVersion"].(string)
	return apiVersion == "" || apiVersionGroup(apiVersion) == dock.APIGroup
}

// apiVersionGroup reads the group of one apiVersion; an ungrouped version has
// none.
func apiVersionGroup(apiVersion string) string {
	if index := strings.Index(apiVersion, "/"); index >= 0 {
		return apiVersion[:index]
	}
	return ""
}

// judgeEntryCreate judges one pin: the instance must be visible to the session,
// the entry's owner is the session account, and spec.applicationRef is the
// complete reference built from the authoritative Application read rather than
// the browser body (DASH-C-30, DASH-C-82, KOSD-C-104).
func (s *Server) judgeEntryCreate(w http.ResponseWriter, r *http.Request, client *desktop.Client, account string, submitted io.Reader) (io.Reader, bool) {
	object, ok := readEntryObject(w, submitted)
	if !ok {
		return nil, false
	}
	spec, _ := object["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
		object["spec"] = spec
	}
	application, _ := spec["application"].(string)
	namespace := entryNamespace(object, r.URL.Query().Get(shortcutNamespace))
	name := entryName(object)
	if namespace == "" || application == "" || name == "" {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "桌面条目必须指明标识、命名空间与应用", "validate")
		return nil, false
	}
	target, err := client.ApplicationOf(r.Context(), desktop.Instance{Namespace: namespace, Application: application})
	switch {
	case errors.Is(err, desktop.ErrInstanceInvisible):
		writeFailure(w, http.StatusNotFound, "not_found", "实例不可见或不存在，无法固定快捷方式", "authorize")
		return nil, false
	case err != nil:
		s.writeDesktopFailure(w, err, "快捷方式写入失败：")
		return nil, false
	}
	spec["owner"] = account
	spec["application"] = target.Name
	spec["applicationRef"] = map[string]any{
		reference.FieldGroup:     api.Group,
		reference.FieldKind:      dock.ApplicationKind,
		reference.FieldNamespace: target.Namespace,
		reference.FieldName:      target.Name,
		reference.FieldUID:       target.UID,
		reference.FieldVersion:   target.ResourceVersion,
	}
	return encodeEntry(w, object)
}

// judgeEntryWrite judges one write to an existing entry: an entry that belongs
// to another account is refused, an entry with no owner is left to the control
// plane's own rule (KOSD-C-60), and the write is bound to the version the
// caller read (DASH-C-82, DASH-C-84, KOSD-C-12).
func (s *Server) judgeEntryWrite(w http.ResponseWriter, r *http.Request, client *desktop.Client, account, name string, submitted io.Reader) (io.Reader, bool) {
	namespace := r.URL.Query().Get(shortcutNamespace)
	if namespace == "" {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "桌面条目必须指明命名空间", "validate")
		return nil, false
	}
	entry, err := client.EntryOf(r.Context(), namespace, name)
	switch {
	case errors.Is(err, desktop.ErrShortcutUnknown):
		writeFailure(w, http.StatusNotFound, "not_found", "快捷方式不存在", "authorize")
		return nil, false
	case err != nil:
		s.writeDesktopFailure(w, err, "快捷方式写入失败：")
		return nil, false
	}
	if entry.Owner != "" && entry.Owner != account {
		writeFailure(w, http.StatusForbidden, "permission_denied", "只可修改本人的快捷方式", "authorize")
		return nil, false
	}
	if entry.Version == "" {
		// Without the version the entry was read at, a condition cannot be
		// matched to the ownership just checked, so nothing is submitted.
		s.writeMissingVersion(w)
		return nil, false
	}
	// A condition the caller submitted is the one the write must be judged
	// against: filling it with the version read here would upgrade a stale
	// request past the control plane's conflict check (KOSD-C-12).
	explicit := r.Header.Get("If-Match")
	if r.Method == http.MethodDelete {
		if explicit == "" {
			r.Header.Set("If-Match", entry.Version)
			return submitted, true
		}
		if explicit != entry.Version {
			s.writeStaleCondition(w)
			return nil, false
		}
		return submitted, true
	}
	object, ok := readEntryObject(w, submitted)
	if !ok {
		return nil, false
	}
	// The body may only describe the entry the path addresses: identity and
	// owner come from the request, not from the submitted document.
	metadata, _ := object["metadata"].(map[string]any)
	if metadata == nil {
		metadata = map[string]any{}
		object["metadata"] = metadata
	}
	metadata["name"] = name
	metadata["namespace"] = namespace
	spec, _ := object["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
		object["spec"] = spec
	}
	// The entry's application identity is fixed at pin time: an ordinary
	// update keeps the stored reference and may neither replace it nor change
	// the display application to another name (DASH-C-30).
	application := entry.Application
	if application == "" {
		if refName, _ := entry.ApplicationRef["name"].(string); refName != "" {
			application = refName
		}
	}
	if application != "" {
		if submittedApplication, _ := spec["application"].(string); submittedApplication != "" && submittedApplication != application {
			writeFailure(w, http.StatusConflict, "conflict", "快捷方式的所属应用不可变更，请移除后重新固定", "write")
			return nil, false
		}
		spec["application"] = application
	}
	if entry.ApplicationRef != nil {
		spec["applicationRef"] = entry.ApplicationRef
	} else {
		delete(spec, "applicationRef")
	}
	if entry.Owner == "" {
		// The entry has no owner: whether this write may proceed is the
		// control plane's rule (KOSD-C-60), so the front neither blocks nor
		// claims it. A body that names an owner is still refused, because a
		// write never hands an entry to an account (DASH-C-82).
		if submitted, has := spec["owner"]; has && submitted != "" {
			writeFailure(w, http.StatusForbidden, "permission_denied", "无归属条目的归属不由请求指定", "authorize")
			return nil, false
		}
	} else {
		spec["owner"] = account
	}
	effective := explicit
	if effective == "" {
		effective = submittedVersion(object)
	}
	switch {
	case effective == "":
		// A write without a condition is bound to the version the ownership
		// check read.
		r.Header.Set("If-Match", entry.Version)
	case effective != entry.Version:
		s.writeStaleCondition(w)
		return nil, false
	}
	return encodeEntry(w, object)
}

// writeStaleCondition refuses a write whose condition does not name the version
// the ownership check read: submitting it would overwrite a change the caller
// never saw (KOSD-C-12).
func (s *Server) writeStaleCondition(w http.ResponseWriter) {
	writeFailure(w, http.StatusConflict, "conflict", "快捷方式已被修改，请重新读取后再提交", "write")
}

// writeMissingVersion answers a write that can carry no version condition: the
// entry's stored version was unreadable and the caller submitted none, so the
// write cannot be bound to the object the caller saw (KOSD-C-12).
func (s *Server) writeMissingVersion(w http.ResponseWriter) {
	writeFailure(w, http.StatusBadGateway, "internal", "快捷方式版本不可读", "read")
}

// submittedVersion reads the version condition one update body carries.
func submittedVersion(object map[string]any) string {
	metadata, _ := object["metadata"].(map[string]any)
	version, _ := metadata["resourceVersion"].(string)
	return version
}

// readEntryObject decodes one submitted entry and refuses anything that is not
// a JSON object: a null or array body must not reach the rewrite below.
func readEntryObject(w http.ResponseWriter, submitted io.Reader) (map[string]any, bool) {
	body, ok := readBounded(w, submitted, "桌面条目请求体")
	if !ok {
		return nil, false
	}
	object := map[string]any{}
	if err := decodeJSON(body, &object); err != nil {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "桌面条目请求体不是合法 JSON", "validate")
		return nil, false
	}
	if object == nil {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "桌面条目请求体必须是 JSON 对象", "validate")
		return nil, false
	}
	return object, true
}

// entryNamespace reads the namespace of one entry body, taking the request's
// own namespace first.
func entryNamespace(object map[string]any, query string) string {
	if query != "" {
		return query
	}
	metadata, _ := object["metadata"].(map[string]any)
	namespace, _ := metadata["namespace"].(string)
	return namespace
}

// entryName reads the entry identity of one create body.
func entryName(object map[string]any) string {
	metadata, _ := object["metadata"].(map[string]any)
	name, _ := metadata["name"].(string)
	return name
}

// encodeEntry renders the judged entry body back to JSON.
func encodeEntry(w http.ResponseWriter, object map[string]any) (io.Reader, bool) {
	encoded, err := json.Marshal(object)
	if err != nil {
		writeFailure(w, http.StatusBadRequest, "invalid_request", "桌面条目请求体无法编码", "validate")
		return nil, false
	}
	return bytes.NewReader(encoded), true
}
