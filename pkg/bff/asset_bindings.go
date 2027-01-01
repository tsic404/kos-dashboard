package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
)

// assetBinding is one application's registered public origins (DASH-C-76,
// KOSD-C-130). A same-origin window application can claim both its entry and
// its backend.health origin under one appID, so one application can carry
// more than one active origin binding.
type assetBinding struct {
	origins   []string
	extension string
}

// originClaim is the part of data.claims.json the asset front needs
// (KOSD-C-130). Draining claims no longer authorize assets.
type originClaim struct {
	AppID string `json:"appID"`
	State string `json:"state"`
}

// recordAssetBindings replaces the snapshot with the application-to-origin
// bindings of the registry this front loaded. An empty registry clears the
// previous snapshot instead of retaining a withdrawn application.
func (s *Server) recordAssetBindings(registry *apphost.Registry) {
	s.saveAssetBindings(bindingsFromRegistry(registry, s.consoleHost))
}

func bindingsFromRegistry(registry *apphost.Registry, consoleHost string) map[string]assetBinding {
	loaded := make(map[string]assetBinding)
	if registry == nil {
		return loaded
	}
	for _, entry := range registry.Apps() {
		origin := entry.Origin()
		if !isOrigin(origin) {
			continue
		}
		if consoleHost != "" && strings.EqualFold(hostOf(origin), consoleHost) {
			continue
		}
		binding := assetBinding{origins: []string{origin}, extension: entry.Extension}
		if backend := entry.BackendOrigin(); isOrigin(backend) &&
			!(consoleHost != "" && strings.EqualFold(hostOf(backend), consoleHost)) &&
			!sameOrigins(origin, backend) {
			binding.origins = append(binding.origins, backend)
		}
		loaded[entry.ID] = binding
	}
	return loaded
}

// loadOriginClaims reads the install-delivered authoritative origin registry.
// The file is read on every check so a withdrawn or restored application takes
// effect without a user session warming a cache (KOSD-C-130).
func loadOriginClaims(path, consoleHost string) map[string]assetBinding {
	bindings := make(map[string]assetBinding)
	raw, err := os.ReadFile(path)
	if err != nil {
		return bindings
	}
	var claims map[string]originClaim
	if err := json.Unmarshal(raw, &claims); err != nil || claims == nil {
		return bindings
	}
	for origin, claim := range claims {
		if !isOrigin(origin) || claim.AppID == "" {
			return map[string]assetBinding{}
		}
		if consoleHost != "" && strings.EqualFold(hostOf(origin), consoleHost) {
			continue
		}
		if claim.State != "active" && claim.State != "draining" {
			return map[string]assetBinding{}
		}
		if claim.State != "active" {
			continue
		}
		current := bindings[claim.AppID]
		distinct := true
		for _, known := range current.origins {
			if sameOrigins(known, origin) {
				distinct = false
				break
			}
		}
		if !distinct {
			return map[string]assetBinding{}
		}
		current.origins = append(current.origins, origin)
		bindings[claim.AppID] = current
	}
	return bindings
}

// refreshAssetBindings reads the currently configured local registration.
// Production uses the mounted KOSD-C-130 claims file; tests and in-process
// fronts use their configured source. With no source, session-loaded bindings
// are the current snapshot.
func (s *Server) refreshAssetBindings() map[string]assetBinding {
	if s.appOriginsFile != "" {
		bindings := loadOriginClaims(s.appOriginsFile, s.consoleHost)
		s.saveAssetBindings(bindings)
		return bindings
	}
	if s.apps != nil {
		registry, err := apphost.LoadFrom(context.Background(), s.apps, s.validation)
		if err != nil {
			s.saveAssetBindings(map[string]assetBinding{})
			return nil
		}
		bindings := bindingsFromRegistry(registry, s.consoleHost)
		s.saveAssetBindings(bindings)
		return bindings
	}
	s.bindingsMu.Lock()
	defer s.bindingsMu.Unlock()
	loaded := make(map[string]assetBinding, len(s.assetBindings))
	for appID, binding := range s.assetBindings {
		loaded[appID] = binding
	}
	return loaded
}

func (s *Server) saveAssetBindings(bindings map[string]assetBinding) {
	s.bindingsMu.Lock()
	s.assetBindings = bindings
	s.bindingsMu.Unlock()
}

// assetBinding returns the currently loaded binding for one application
// identifier. Client forwarding headers are never consulted (DASH-C-76).
func (s *Server) assetBinding(appID string) (assetBinding, bool) {
	bindings := s.refreshAssetBindings()
	entry, found := bindings[appID]
	return entry, found
}

// assetRequestOriginBound checks the request's public authority against the
// loaded binding of the application named in the path (DASH-C-76).
func (s *Server) assetRequestOriginBound(r *http.Request, binding assetBinding) bool {
	for _, origin := range binding.origins {
		if host := hostOf(origin); host != "" && strings.EqualFold(r.Host, host) {
			return true
		}
	}
	return false
}

// assetPackageBound confirms the path names the declared extension when the
// binding source carries it. Claims files carry app+origin only; the signed
// credential binds extension, application, version and digest (KOSD-C-73).
func assetPackageBound(binding assetBinding, asset apphost.Asset) bool {
	return binding.extension == "" || binding.extension == asset.Extension
}

// appOriginBindingsLoaded reports the application origin bindings the front
// loaded: the configured application origins are valid and do not share the
// console origin, and at least one installed application-origin binding was
// actually loaded (KOSD-C-130, KOSD-F-18).
func (s *Server) appOriginBindingsLoaded() bool {
	if len(s.configuredOrigins) == 0 {
		return false
	}
	for _, origin := range s.configuredOrigins {
		if !isOrigin(origin) {
			return false
		}
		if s.consoleHost != "" && strings.EqualFold(hostOf(origin), s.consoleHost) {
			return false
		}
	}
	bindings := s.refreshAssetBindings()
	if len(bindings) == 0 {
		return false
	}
	for _, origin := range s.configuredOrigins {
		backed := false
		for _, binding := range bindings {
			for _, boundOrigin := range binding.origins {
				if sameOrigins(origin, boundOrigin) {
					backed = true
					break
				}
			}
			if backed {
				break
			}
		}
		if !backed {
			return false
		}
	}
	return true
}
