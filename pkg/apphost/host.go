package apphost

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tsic404/kosd/pkg/controlplane"
)

// The audit verbs the app host writes (KOSD-C-14): granting a capability,
// revoking it, and every attempt to use one. The object is the application, so a
// record answers which application a capability belonged to.
const (
	// VerbGrant records a capability the account granted.
	VerbGrant = "grant"
	// VerbRevoke records a capability the account revoked.
	VerbRevoke = "revoke"
	// VerbUse records one attempt to use a capability.
	VerbUse = "use"
)

// appObjectGroup names the application in audit records; it is the extension
// group the `App` contribution belongs to, not a kernel group.
const appObjectGroup = "apps.kos.tsic.top"

// Config wires the app host.
type Config struct {
	// Now supplies the clock; defaults to time.Now.
	Now func() time.Time
	// WindowTTL bounds one window registration; zero uses DefaultWindowTTL.
	WindowTTL time.Duration
	// Auditor records capability grants, revocations and uses (KOSD-C-14); nil
	// records nothing.
	Auditor controlplane.Auditor
}

// Host is the application host's session state: the window instances, the
// short-lived tokens bound to them and the account's capability grants
// (KOSD-C-75). It holds no cluster credential of its own.
type Host struct {
	mu sync.Mutex
	// mintMu serializes a handshake's mint-and-record with a close's
	// revoke-and-remove, so a close cannot miss a token the control plane just
	// minted and a late handshake cannot revive a closed window (KOSD-C-75).
	mintMu    sync.Mutex
	now       func() time.Time
	windowTTL time.Duration
	auditor   controlplane.Auditor
	windows   map[string]*Window
	tokens    map[[32]byte]TokenBinding
	grants    map[string]map[string]map[string]PermissionState
	declared  map[string]Declared
}

// New builds the application host.
func New(config Config) *Host {
	host := &Host{
		now:       config.Now,
		windowTTL: config.WindowTTL,
		auditor:   config.Auditor,
		windows:   make(map[string]*Window),
		tokens:    make(map[[32]byte]TokenBinding),
		grants:    make(map[string]map[string]map[string]PermissionState),
		declared:  make(map[string]Declared),
	}
	if host.now == nil {
		host.now = time.Now
	}
	if host.windowTTL <= 0 {
		host.windowTTL = DefaultWindowTTL
	}
	return host
}

// Open registers a window instance for one application (DASH-C-30). The opening
// set is browser session state (DASH-C-74), so a single-mode application answers
// the instance open in the same browser session and no other: a reload, a second
// tab of the same session and a second browser all see the instance the opening
// session owns. An application the caller cannot see is refused exactly as one
// that is not installed.
func (h *Host) Open(registry *Registry, conversation, account, appID string) (Window, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, installed := registryApp(registry, appID)
	if !installed {
		return Window{}, false, ErrAppUnavailable
	}
	// The document this window loads may connect to the service the manifest
	// declared, so the asset origin reads the declaration while it is at hand
	// (DASH-C-76).
	h.declared[entry.ID] = Declared{Origin: entry.Origin(), BackendOrigin: entry.BackendOrigin()}
	now := h.now()
	if entry.Window.Mode == WindowModeSingle {
		for _, window := range h.windows {
			if window.conversation != conversation || window.Account != account || window.AppID != appID {
				continue
			}
			if window.State == InstanceStateClosing || window.State == InstanceStateError {
				continue
			}
			h.focusLocked(conversation, account, window.ID)
			return *window, false, nil
		}
	}
	window := &Window{
		ID:             newID(),
		AppID:          entry.ID,
		Account:        account,
		Origin:         entry.Origin(),
		State:          InstanceStateOpening,
		IsFocused:      true,
		DefaultWidth:   entry.Window.Width,
		DefaultHeight:  entry.Window.Height,
		DefaultState:   entry.Window.DefaultState,
		Mode:           entry.Window.Mode,
		OpenedAt:       now.UTC(),
		ExpiresAt:      now.Add(h.windowTTL).UTC(),
		HandshakeNonce: newID(),
		conversation:   conversation,
	}
	for _, other := range h.windows {
		if other.conversation == conversation && other.Account == account {
			other.IsFocused = false
		}
	}
	h.windows[window.ID] = window
	return *window, true, nil
}

// Apply settles one account's windows whose application went away: those windows
// enter the error state and their tokens stop working, while every other
// application's windows are untouched (DASH-C-30, KOSD-C-75). The registry is
// read as one caller's session (KOSD-C-59), so it only ever settles that
// caller's windows.
func (h *Host) Apply(registry *Registry, account string) {
	if registry == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, window := range h.windows {
		if window.Account != account {
			continue
		}
		if window.State == InstanceStateError || window.State == InstanceStateClosing {
			continue
		}
		if _, installed := registry.App(window.AppID); !installed {
			window.State = InstanceStateError
			h.revokeWindowLocked(window.ID)
		}
	}
}

// Windows lists the browser session's instances, newest first, with the state
// each is in. An instance whose application was uninstalled keeps its error state,
// so the shell can show the failure and refuse to reopen it (DASH-C-30).
func (h *Host) Windows(conversation, account string) []Window {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked()
	windows := make([]Window, 0, len(h.windows))
	for _, window := range h.windows {
		if window.Account != account || window.conversation != conversation {
			continue
		}
		windows = append(windows, *window)
	}
	sort.Slice(windows, func(left, right int) bool {
		return windows[left].OpenedAt.After(windows[right].OpenedAt)
	})
	return windows
}

// WindowTokenRequest names the window the console takes a token for (KOSD-C-75).
type WindowTokenRequest struct {
	// Application is the application identifier the declaration carries.
	Application string
	// Extension is the identifier of the extension the application belongs to.
	Extension string
	// WindowID is the window instance the token is bound to.
	WindowID string
	// Origin is the entry origin the window was opened from.
	Origin string
}

// WindowToken is one token the control plane minted for a window: the value the
// window receives once, and the deadline the control plane judges it by.
type WindowToken struct {
	// Value is the token; the host keeps only its digest (KOSD-C-14).
	Value string
	// ExpiresAt is the deadline the control plane recorded.
	ExpiresAt time.Time
}

// TokenIssuer mints the token one window holds. The control plane owns the
// token table and is the only point that judges a token (KOSD-C-86), so the host
// relays a value it never chose instead of minting one the control plane would
// refuse.
type TokenIssuer interface {
	IssueWindowToken(ctx context.Context, request WindowTokenRequest) (WindowToken, error)
}

// TokenRevoker ends one window's token at the control plane, which is what
// closing a window does (KOSD-C-75). The control plane minted the token, so only
// it can end it; the front supplies the session the token was minted with.
type TokenRevoker interface {
	RevokeWindowToken(ctx context.Context, windowID string) error
}

// pendingHandshake is one handshake the host already judged and whose token the
// control plane is still minting.
type pendingHandshake struct {
	request      WindowTokenRequest
	binding      TokenBinding
	capabilities []string
}

// Handshake runs the console side of the `ready` handshake (KOSD-C-75): the
// message origin must be the application origin the window was opened for, the
// nonce must be the one the open answer handed the shell, and the message must
// be a `ready` of this shape. Only then does the control plane mint the token,
// through issuer, and the host delivers it once.
//
// The mint runs outside the state lock: a slow control plane must not stop
// every window from being read. It runs inside mintMu instead, which serializes
// it with a close, so a close never misses the token a handshake just recorded
// and a handshake that arrives later finds no open window to revive (KOSD-C-75).
// The window is marked as handshaking for the duration, which is what keeps a
// second handshake from taking a second token.
func (h *Host) Handshake(ctx context.Context, registry *Registry, account, windowID, origin, nonce string,
	message []byte, issuer TokenIssuer) (Init, error) {
	if issuer == nil {
		return Init{}, ErrTokenIssuerMissing
	}
	h.mintMu.Lock()
	defer h.mintMu.Unlock()
	pending, err := h.beginHandshake(registry, account, windowID, origin, nonce, message)
	if err != nil {
		return Init{}, err
	}
	token, err := issuer.IssueWindowToken(ctx, pending.request)
	if err != nil {
		h.abandonHandshake(windowID)
		return Init{}, err
	}
	return h.finishHandshake(windowID, pending, token)
}

// beginHandshake judges one ready message and reserves the window's one
// handshake. The reservation lasts until finishHandshake or abandonHandshake.
func (h *Host) beginHandshake(registry *Registry, account, windowID, origin, nonce string,
	message []byte) (pendingHandshake, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked()
	window, found := h.windows[windowID]
	if !found || window.Account != account {
		return pendingHandshake{}, ErrWindowUnknown
	}
	if window.State == InstanceStateError || window.State == InstanceStateClosing {
		return pendingHandshake{}, ErrAppUnavailable
	}
	entry, installed := registryApp(registry, window.AppID)
	if !installed {
		window.State = InstanceStateError
		h.revokeWindowLocked(window.ID)
		return pendingHandshake{}, ErrAppUnavailable
	}
	if !sameOriginString(origin, window.Origin) {
		return pendingHandshake{}, ErrOriginMismatch
	}
	if !sameSecret(nonce, window.HandshakeNonce) {
		return pendingHandshake{}, ErrNonceMismatch
	}
	ready, err := DecodeReady(message)
	if err != nil {
		return pendingHandshake{}, err
	}
	if ready.Window != "" && ready.Window != window.ID {
		return pendingHandshake{}, ErrWindowUnknown
	}
	if window.HasToken || window.handshaking {
		return pendingHandshake{}, ErrHandshakeOnce
	}
	window.handshaking = true
	capabilities := declaredPermissions(entry)
	return pendingHandshake{
		request: WindowTokenRequest{
			Application: entry.ID,
			Extension:   entry.Extension,
			WindowID:    window.ID,
			Origin:      window.Origin,
		},
		binding: TokenBinding{
			AppID:       entry.ID,
			Account:     account,
			WindowID:    window.ID,
			Permissions: capabilities,
		},
		capabilities: capabilities,
	}, nil
}

// finishHandshake records the minted token's digest against the window and
// answers the init payload. The value itself never stays here.
func (h *Host) finishHandshake(windowID string, pending pendingHandshake, token WindowToken) (Init, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	window, found := h.windows[windowID]
	if !found || window.Account != pending.binding.Account || !window.handshaking ||
		window.State == InstanceStateClosing || window.State == InstanceStateError {
		// The window ended while the control plane minted; the record it wrote
		// expires on its own deadline (KOSD-C-75).
		return Init{}, ErrWindowUnknown
	}
	binding := pending.binding
	binding.ExpiresAt = token.ExpiresAt
	h.tokens[DigestOf(token.Value)] = binding
	window.handshaking = false
	window.HasToken = true
	window.State = InstanceStateNormal
	return Init{
		Type:         MessageInit,
		Token:        token.Value,
		Theme:        DefaultTheme,
		Capabilities: pending.capabilities,
		ExpiresAt:    token.ExpiresAt,
	}, nil
}

// abandonHandshake releases the reservation of a handshake whose mint failed, so
// a retry may still deliver the token. A window that ended stays ended.
func (h *Host) abandonHandshake(windowID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if window, found := h.windows[windowID]; found {
		window.handshaking = false
	}
}

// Authenticate resolves one application token. An expired or revoked token, a
// closed window and an uninstalled application all refuse alike: the application
// must be reopened (KOSD-C-75).
func (h *Host) Authenticate(value string) (TokenBinding, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.authenticateLocked(value)
}

// authenticateLocked resolves one token without taking the lock.
func (h *Host) authenticateLocked(value string) (TokenBinding, error) {
	h.pruneLocked()
	binding, found := h.tokens[DigestOf(value)]
	if !found {
		return TokenBinding{}, ErrTokenInvalid
	}
	return binding, nil
}

// OriginOf names the entry origin the window of one token was opened for. The
// front permits exactly that source to read the window's answers (KOSD-C-87).
func (h *Host) OriginOf(value string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	binding, err := h.authenticateLocked(value)
	if err != nil {
		return "", false
	}
	window, found := h.windows[binding.WindowID]
	if !found || window.Origin == "" {
		return "", false
	}
	return window.Origin, true
}

// Origins lists the entry origins of the windows this host holds: the active
// applications a preflight may name (KOSD-C-87).
func (h *Host) Origins() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked()
	origins := make([]string, 0, len(h.windows))
	seen := make(map[string]bool, len(h.windows))
	for _, window := range h.windows {
		if window.Origin == "" || window.State == InstanceStateError || seen[window.Origin] {
			continue
		}
		seen[window.Origin] = true
		origins = append(origins, window.Origin)
	}
	sort.Strings(origins)
	return origins
}

// Declared names what one opened application declared: the entry origin its
// document runs on and the origin of the service it declared, empty when it
// declared none (DASH-C-76, KOSD-C-87).
func (h *Host) Declared(appID string) (Declared, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	declared, found := h.declared[appID]
	return declared, found
}

// Declared is one application as the host learned it from the registry when a
// window was opened.
type Declared struct {
	// Origin is the entry origin the application document runs on.
	Origin string
	// BackendOrigin is the origin of the service the manifest declared.
	BackendOrigin string
}

// Close ends one window and its token (KOSD-C-75). The control plane minted the
// token, so the caller supplies the revoker that ends it; the window is removed
// locally only after that call succeeds, which keeps a close the control plane
// could not record open and retryable. It takes the same serialization a
// handshake takes, so a token minted while this call waits is ended here and a
// handshake that arrives afterwards finds no window to revive.
func (h *Host) Close(ctx context.Context, account, windowID string, revoker TokenRevoker) error {
	h.mintMu.Lock()
	defer h.mintMu.Unlock()
	h.mu.Lock()
	h.pruneLocked()
	window, found := h.windows[windowID]
	if !found || window.Account != account {
		h.mu.Unlock()
		return ErrWindowUnknown
	}
	delivered := window.HasToken
	h.mu.Unlock()
	if delivered && revoker != nil {
		if err := revoker.RevokeWindowToken(ctx, windowID); err != nil {
			return fmt.Errorf("app host: end the window's token: %w", err)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	window, found = h.windows[windowID]
	if !found {
		// Another close ended it while this one ended the token.
		return nil
	}
	window.State = InstanceStateClosing
	window.handshaking = false
	h.revokeWindowLocked(windowID)
	return nil
}

// RevokeAccount ends every window and token one account holds, which is what a
// sign-out does (KOSD-C-75).
func (h *Host) RevokeAccount(account string) {
	h.mintMu.Lock()
	defer h.mintMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, window := range h.windows {
		if window.Account == account {
			window.State = InstanceStateClosing
			window.handshaking = false
			h.revokeWindowLocked(window.ID)
		}
	}
	delete(h.grants, account)
}

// PermissionState reports one account's answer to one capability: granted, revoked
// by the user, or pending when it was never resolved.
func (h *Host) PermissionState(account, appID, permission string) PermissionState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.permissionStateLocked(account, appID, permission)
}

// Grant records the user's confirmation of one capability and audits it
// (KOSD-C-75, KOSD-C-14). A capability outside the fixed set or undeclared by the
// application is refused.
func (h *Host) Grant(ctx context.Context, registry *Registry, account, appID, permission string) error {
	if !isPermission(permission) {
		return ErrPermissionUnknown
	}
	entry, installed := registryApp(registry, appID)
	if !installed {
		return ErrAppUnavailable
	}
	if !declares(entry, permission) {
		return ErrPermissionUndeclared
	}
	h.mu.Lock()
	if h.grants[account] == nil {
		h.grants[account] = make(map[string]map[string]PermissionState)
	}
	if h.grants[account][appID] == nil {
		h.grants[account][appID] = make(map[string]PermissionState)
	}
	h.grants[account][appID][permission] = PermissionGranted
	h.mu.Unlock()
	h.audit(ctx, account, entry, permission, VerbGrant, controlplane.ResultAccepted)
	return nil
}

// Revoke withdraws one capability and audits it (KOSD-C-75, KOSD-C-14). Only that
// capability stops: the account's other confirmations stand and the window keeps
// its token, so a revoked capability does not take the running application's
// other capabilities or its handshake with it. A capability the application never
// declared is refused instead of being recorded as revoked.
func (h *Host) Revoke(ctx context.Context, registry *Registry, account, appID, permission string) error {
	if !isPermission(permission) {
		return ErrPermissionUnknown
	}
	entry, installed := registryApp(registry, appID)
	if !installed {
		return ErrAppUnavailable
	}
	if !declares(entry, permission) {
		return ErrPermissionUndeclared
	}
	h.mu.Lock()
	if h.grants[account] == nil {
		h.grants[account] = make(map[string]map[string]PermissionState)
	}
	if h.grants[account][appID] == nil {
		h.grants[account][appID] = make(map[string]PermissionState)
	}
	h.grants[account][appID][permission] = PermissionRevoked
	h.mu.Unlock()
	h.audit(ctx, account, entry, permission, VerbRevoke, controlplane.ResultAccepted)
	return nil
}

// permissionStateLocked reads one answer without taking the lock.
func (h *Host) permissionStateLocked(account, appID, permission string) PermissionState {
	if state, found := h.grants[account][appID][permission]; found {
		return state
	}
	return PermissionPending
}

// Use judges one capability use of a window and audits the attempt (KOSD-C-14).
// A capability the account never confirmed is refused with ErrConsentRequired,
// so the console asks before the application may use it (KOSD-C-75).
func (h *Host) Use(ctx context.Context, registry *Registry, account, windowID, permission string) (TokenBinding, error) {
	binding, ok := h.bindingOfWindow(account, windowID)
	if !ok {
		return TokenBinding{}, ErrTokenInvalid
	}
	if !isPermission(permission) {
		return TokenBinding{}, ErrPermissionUnknown
	}
	entry, installed := registryApp(registry, binding.AppID)
	if !installed {
		return TokenBinding{}, ErrAppUnavailable
	}
	if !declares(entry, permission) {
		return TokenBinding{}, ErrPermissionUndeclared
	}
	state := h.PermissionState(binding.Account, binding.AppID, permission)
	switch state {
	case PermissionGranted:
		h.audit(ctx, binding.Account, entry, permission, VerbUse, controlplane.ResultAccepted)
		return binding, nil
	case PermissionRevoked:
		h.audit(ctx, binding.Account, entry, permission, VerbUse, controlplane.ResultRejected)
		return TokenBinding{}, ErrPermissionRevoked
	default:
		h.audit(ctx, binding.Account, entry, permission, VerbUse, controlplane.ResultRejected)
		return TokenBinding{}, ErrConsentRequired
	}
}

// PermissionState is one account's answer to a capability request.
type PermissionState string

const (
	// PermissionPending is a capability the user never confirmed.
	PermissionPending PermissionState = "pending"
	// PermissionGranted is a capability the user confirmed.
	PermissionGranted PermissionState = "granted"
	// PermissionRevoked is a capability the user confirmed and then withdrew.
	PermissionRevoked PermissionState = "revoked"
)

// focusLocked makes one window its own browser session's focused instance. The
// focus mark is session state like the opening set itself, so one browser never
// reads a focus another browser set (DASH-C-74).
func (h *Host) focusLocked(conversation, account, windowID string) {
	for id, window := range h.windows {
		if window.Account == account && window.conversation == conversation {
			window.IsFocused = id == windowID
		}
	}
}

// pruneLocked drops the windows whose lifetime ended or whose close was
// requested, and every token that expired or lost its window.
func (h *Host) pruneLocked() {
	now := h.now()
	for id, window := range h.windows {
		if now.After(window.ExpiresAt) || window.State == InstanceStateClosing {
			delete(h.windows, id)
		}
	}
	for digest, binding := range h.tokens {
		if now.After(binding.ExpiresAt) {
			delete(h.tokens, digest)
			continue
		}
		if _, found := h.windows[binding.WindowID]; !found {
			delete(h.tokens, digest)
		}
	}
}

// revokeWindowLocked deletes every token bound to one window.
func (h *Host) revokeWindowLocked(windowID string) {
	for digest, binding := range h.tokens {
		if binding.WindowID == windowID {
			delete(h.tokens, digest)
		}
	}
}

// audit appends one capability record. A nil auditor has no trail to append to.
func (h *Host) audit(ctx context.Context, account string, entry Entry, permission, verb, result string) {
	if h.auditor == nil {
		return
	}
	_ = h.auditor.Record(ctx, controlplane.AuditRecord{
		Actor: account,
		Object: controlplane.ObjectRef{
			Group: appObjectGroup, Kind: "App", Name: entry.ID,
		},
		Verb:       verb + ":" + permission,
		Result:     result,
		Source:     "kos-dashboard/app-host",
		Extension:  entry.Extension,
		OccurredAt: h.now().UTC(),
	})
}

// declaredPermissions lists the capabilities one manifest declares.
func declaredPermissions(entry Entry) []string {
	permissions := make([]string, 0, len(entry.Permissions))
	for _, permission := range entry.Permissions {
		if isPermission(permission) {
			permissions = append(permissions, permission)
		}
	}
	sort.Strings(permissions)
	return permissions
}

// declares reports whether one manifest declared a capability.
func declares(entry Entry, permission string) bool {
	for _, declared := range entry.Permissions {
		if declared == permission {
			return true
		}
	}
	return false
}

// registryApp resolves one application in the caller's registry.
func registryApp(registry *Registry, appID string) (Entry, bool) {
	if registry == nil {
		return Entry{}, false
	}
	return registry.App(appID)
}

// Init is the console's answer to a `ready` message: the token, the theme and the
// capabilities the application may use (KOSD-C-75). The token is delivered once
// and never read back (KOSD-C-14).
type Init struct {
	// Type is the message name the shell posts.
	Type string `json:"type"`
	// Token is the short-lived application token.
	Token string `json:"token"`
	// Theme is the console's active theme, so the frame renders consistently.
	Theme string `json:"theme"`
	// Capabilities are the capabilities the application declared.
	Capabilities []string `json:"capabilities"`
	// ExpiresAt is when the token stops being usable.
	ExpiresAt time.Time `json:"expiresAt"`
}

// Ready is one `ready` message an application posts (KOSD-C-75).
type Ready struct {
	// Type is the message name; it must be "ready".
	Type string `json:"type"`
	// Window optionally names the instance; a mismatch is refused.
	Window string `json:"window,omitempty"`
}

// DecodeReady validates the shape of one `ready` message. Unknown fields are
// refused, so a message the console does not understand has no effect.
func DecodeReady(message []byte) (Ready, error) {
	var ready Ready
	decoder := json.NewDecoder(bytes.NewReader(message))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&ready); err != nil {
		return Ready{}, fmt.Errorf("app host: read ready message: %w", err)
	}
	if ready.Type != MessageReady {
		return Ready{}, fmt.Errorf("app host: message type %q is not %q", ready.Type, MessageReady)
	}
	return ready, nil
}

// sameOriginString compares two origins case-insensitively.
func sameOriginString(left, right string) bool {
	return left != "" && right != "" && strings.EqualFold(left, right)
}

// newID draws one URL-safe identity.
func newID() string {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// bindingOfWindow resolves the token binding of one window the account holds.
func (h *Host) bindingOfWindow(account, windowID string) (TokenBinding, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked()
	window, found := h.windows[windowID]
	if !found || window.Account != account {
		return TokenBinding{}, false
	}
	for _, binding := range h.tokens {
		if binding.WindowID == windowID {
			return binding, true
		}
	}
	return TokenBinding{}, false
}
