// Command kos-dashboard serves the browser front of the desktop: the
// control-plane API proxy, the session bootstrap, the desktop page, the event
// stream and the window-application host (DASH-C-22, DASH-C-30, KOSD-C-12,
// KOSD-C-63, KOSD-C-73, KOSD-C-75).
//
// The control plane keeps accounts and sessions; this process holds no cluster
// credential and forwards every read and write as the caller's session
// (KOSD-F-9).
package main

import (
	"encoding/base64"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/tsic404/kos-dashboard/pkg/apphost"
	"github.com/tsic404/kos-dashboard/pkg/bff"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("kos-dashboard stopped", "error", err)
		os.Exit(1)
	}
}

const (
	defaultAssetServiceDNS = "kos-dashboard-assets.kos-system.svc.cluster.local"
	defaultAppOriginsFile  = "/run/kos-dashboard/app-origins/claims.json"
)

// options is the process configuration the command line names.
type options struct {
	address         string
	upstream        string
	secure          bool
	frameOrigins    []string
	consoleOrigin   string
	appAssetsRoot   string
	allowInsecure   bool
	assetAddress    string
	assetTLSDir     string
	assetServiceDNS string
	appOriginsFile  string
}

// parseOptions reads the process configuration. -frame-origin repeats, so every
// origin the operator names is framed and not only the last one (KOSD-F-18).
func parseOptions(args []string) (options, error) {
	parsed := options{}
	flags := flag.NewFlagSet("kos-dashboard", flag.ContinueOnError)
	flags.StringVar(&parsed.address, "address", ":8080", "listen address of the browser front")
	flags.StringVar(&parsed.upstream, "upstream", "http://127.0.0.1:8081", "control-plane API base URL")
	flags.BoolVar(&parsed.secure, "secure-cookies", false,
		"mark the session and asset-grant cookies Secure (set behind TLS)")
	flags.StringVar(&parsed.consoleOrigin, "console-origin", "",
		"origin the console is served from; required, and no application entry may share it (KOSD-F-18)")
	flags.StringVar(&parsed.appAssetsRoot, "app-assets-root", "",
		"directory the verified application packages are unpacked under, as <extension>/<application>/<version>/<digest>/<asset> (KOSD-C-73)")
	flags.BoolVar(&parsed.allowInsecure, "allow-insecure-app-entries", false,
		"admit plain-HTTP application entries on a loopback host, which is how a local deployment serves an application (KOSD-C-73)")
	flags.StringVar(&parsed.assetAddress, "asset-address", "",
		"listen address of the cluster-internal HTTPS asset listener (KOSD-C-130); empty disables it")
	flags.StringVar(&parsed.assetTLSDir, "asset-tls-dir", "/run/kos-dashboard/assets-tls",
		"directory holding the install-delivered tls.crt, tls.key and ca.crt for the internal asset listener (KOSD-C-130, ADM-C-77)")
	flags.StringVar(&parsed.assetServiceDNS, "asset-service-dns", defaultAssetServiceDNS,
		"full Service DNS name the install-delivered asset certificate must cover (KOSD-C-130)")
	flags.StringVar(&parsed.appOriginsFile, "app-origins-file", defaultAppOriginsFile,
		"mounted claims.json of ConfigMap/kosd-app-origins; when set, asset bindings load without a user session and follow the current registration (KOSD-C-130)")
	flags.Func("frame-origin", "application origin a window may frame (repeatable)", func(origin string) error {
		if origin == "" {
			return fmt.Errorf("frame-origin names no origin")
		}
		parsed.frameOrigins = append(parsed.frameOrigins, origin)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if parsed.assetAddress == "" {
		set := map[string]bool{}
		flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
		if !set["asset-tls-dir"] {
			parsed.assetTLSDir = ""
		}
		if !set["asset-service-dns"] {
			parsed.assetServiceDNS = ""
		}
		if !set["app-origins-file"] {
			parsed.appOriginsFile = ""
		}
	}
	return parsed, nil
}

// validate judges what the process cannot serve without. Both checks fail at
// start rather than at the first window: the console origin is the one guard
// keeping an application entry off the console origin (KOSD-F-18), and this
// process is the only one that can sign the asset addresses it serves, because
// the signature uses the session seal key (KOSD-C-73).
func (o options) validate() error {
	if o.consoleOrigin == "" {
		return fmt.Errorf("-console-origin is required: an application entry may never share the console origin (KOSD-F-18)")
	}
	parsed, err := url.Parse(o.consoleOrigin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("-console-origin %q is not an origin", o.consoleOrigin)
	}
	if parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("-console-origin %q is not an origin: it names no path", o.consoleOrigin)
	}
	if o.appAssetsRoot == "" {
		return fmt.Errorf("-app-assets-root is required: a window is opened on a signed asset address this process serves (KOSD-C-73)")
	}
	if o.assetAddress != "" && o.assetTLSDir == "" {
		return fmt.Errorf("-asset-tls-dir is required when -asset-address is set: the internal asset Service terminates TLS with the install-delivered certificate (KOSD-C-130)")
	}
	if o.assetAddress != "" && o.assetServiceDNS == "" {
		return fmt.Errorf("-asset-service-dns is required when -asset-address is set: the internal asset certificate must cover the fixed Service DNS name (KOSD-C-130)")
	}
	if o.assetAddress != "" && o.appOriginsFile == "" {
		return fmt.Errorf("-app-origins-file is required when -asset-address is set: asset origin bindings must load without a user session (KOSD-C-130)")
	}
	return nil
}

// run reads the process configuration and serves until it fails.
func run(args []string) error {
	config, err := parseOptions(args)
	if err != nil {
		return err
	}
	if err := config.validate(); err != nil {
		return err
	}
	key, err := sessionKey()
	if err != nil {
		return err
	}
	server, parsed, err := newServer(config, key)
	if err != nil {
		return err
	}
	listener := &http.Server{
		Addr:              config.address,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if config.assetAddress == "" {
		slog.Info("kos-dashboard listening", "address", config.address, "upstream", parsed.String(),
			"consoleOrigin", config.consoleOrigin, "appAssetsRoot", config.appAssetsRoot)
		return listener.ListenAndServe()
	}
	assetListener := newAssetListener(config, server)
	errs := make(chan error, 2)
	go func() { errs <- listener.ListenAndServe() }()
	go func() {
		errs <- assetListener.ListenAndServeTLS("", "")
	}()
	slog.Info("kos-dashboard listening", "address", config.address, "upstream", parsed.String(),
		"consoleOrigin", config.consoleOrigin, "appAssetsRoot", config.appAssetsRoot,
		"assetAddress", config.assetAddress, "assetTLSDir", config.assetTLSDir,
		"assetServiceDNS", config.assetServiceDNS)
	err = <-errs
	_ = listener.Close()
	_ = assetListener.Close()
	return err
}

// newAssetListener builds the cluster-internal HTTPS listener KOSD-C-130 puts
// behind Service/kos-dashboard-assets. It serves only the signed asset routes
// and the private readiness probe, and terminates TLS with the install-delivered
// certificate whose SAN covers kos-dashboard-assets.<namespace>.svc.cluster.local.
func newAssetListener(config options, server *bff.Server) *http.Server {
	return &http.Server{
		Addr:              config.assetAddress,
		Handler:           server.InternalHandler(),
		TLSConfig:         server.AssetTLSConfig(),
		ReadHeaderTimeout: 10 * time.Second,
	}
}

// newServer builds the browser front from one parsed configuration. The asset
// root is wired as the store the signed asset addresses are served from
// (KOSD-C-73).
func newServer(config options, key []byte) (*bff.Server, *url.URL, error) {
	parsed, err := url.Parse(config.upstream)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, nil, fmt.Errorf("upstream %q is not a base URL", config.upstream)
	}
	var assets apphost.AssetStore
	if config.appAssetsRoot != "" {
		assets = &apphost.DirAssets{Root: config.appAssetsRoot}
	}
	assetTLSDir, assetServiceDNS, appOriginsFile := "", "", ""
	if config.assetAddress != "" {
		assetTLSDir = config.assetTLSDir
		assetServiceDNS = config.assetServiceDNS
		appOriginsFile = config.appOriginsFile
	} else {
		if config.assetTLSDir != "/run/kos-dashboard/assets-tls" {
			assetTLSDir = config.assetTLSDir
		}
		if config.assetServiceDNS != defaultAssetServiceDNS {
			assetServiceDNS = config.assetServiceDNS
		}
		if config.appOriginsFile != defaultAppOriginsFile {
			appOriginsFile = config.appOriginsFile
		}
	}
	server, err := bff.New(bff.Config{
		Upstream:             parsed,
		SealKey:              key,
		SecureCookies:        config.secure,
		FrameOrigins:         config.frameOrigins,
		ConsoleOrigin:        config.consoleOrigin,
		AllowInsecureEntries: config.allowInsecure,
		AssetFiles:           assets,
		AssetTLSDir:          assetTLSDir,
		AssetServiceDNS:      assetServiceDNS,
		AppOriginsFile:       appOriginsFile,
	})
	if err != nil {
		return nil, nil, err
	}
	return server, parsed, nil
}

// sessionKey reads the cookie seal key. Without one the process draws a random
// key, which ends every session when it restarts.
func sessionKey() ([]byte, error) {
	encoded := os.Getenv("KOS_DASHBOARD_SESSION_KEY")
	if encoded == "" {
		slog.Warn("KOS_DASHBOARD_SESSION_KEY is unset; sessions end when this process restarts")
		return nil, nil
	}
	key, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("KOS_DASHBOARD_SESSION_KEY is not base64: %w", err)
	}
	return key, nil
}
