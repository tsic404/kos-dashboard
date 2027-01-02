# Local entry points for the desktop front. CI runs `lint`, `unit`, `coverage`,
# `acceptance`, `smoke` and `package`, one step per target.
#
# The browser shell is plain ES modules with no build step, so its entry points
# are a syntax check and the Node test runner; the unit cases run in `unit` and
# the browser-side acceptance cases in `acceptance`. `package` is the build
# entry: the only way an installable artifact is produced. Nothing here pushes
# or publishes: the repository is the delivery.

SHELL := /bin/sh
GO ?= go
JS ?= node
ARTIFACT_DIR ?= dist
CONTROLLER_IMAGE ?=
ENVTEST_K8S_VERSION ?= 1.37.0
ENVTEST_ASSETS ?= $(CURDIR)/bin/envtest
# The release publishes one sha512 sidecar per archive; hosts without coreutils
# can pass SHA512SUM="shasum -a 512".
SHA512SUM ?= sha512sum
PLATFORM := $(shell $(GO) env GOOS)-$(shell $(GO) env GOARCH)
ENVTEST_ARCHIVE := envtest-v$(ENVTEST_K8S_VERSION)-$(PLATFORM).tar.gz
ENVTEST_URL := https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-v$(ENVTEST_K8S_VERSION)/$(ENVTEST_ARCHIVE)
ENVTEST_STAMP := $(ENVTEST_ASSETS)/.version
# Binaries a usable asset directory must provide; the re-download decision and
# the post-unpack check read this same list, so a partial unpack stays unusable.
ENVTEST_BINARIES := kube-apiserver etcd

.PHONY: all build verify fmt-check vet js-check js-unit js-acceptance js-test lint unit smoke test coverage acceptance acceptance-window-layout package envtest-version envtest-assets clean

all: verify test

build:
	$(GO) build ./...

# package writes the extension package, its digest sidecar and the system
# component object that installs it (KOSD-C-17). A release passes the
# digest-pinned controller image through CONTROLLER_IMAGE; an empty value packs
# a package that declares no controller runtime.
package:
	$(GO) run ./cmd/package -output $(ARTIFACT_DIR) -controller-image "$(CONTROLLER_IMAGE)"

verify: fmt-check vet

fmt-check:
	@unformatted=$$(gofmt -l $$(git ls-files '*.go')); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt required for:"; echo "$$unformatted"; exit 1; \
	fi

vet:
	$(GO) vet ./...

# js-check parses every module the browser loads; a syntax error is caught here
# rather than in a browser console.
js-check:
	@for file in $$(git ls-files '*.js'); do $(JS) --check "$$file" || exit 1; done

# js-unit runs the browser shell's unit cases: tests/shell covers the modules
# under pkg/bff/assets/shell. The cases assert UTC timestamps, so the zone is
# pinned for the same result outside a UTC host.
js-unit:
	TZ=UTC $(JS) --test tests/shell/*.test.js

# js-acceptance runs the browser-side cases that sit beside the Go acceptance
# suites; they are integration evidence, not part of the unit selection.
js-acceptance:
	TZ=UTC $(JS) --test tests/acceptance/*/*.test.js

js-test: js-unit js-acceptance

lint: fmt-check vet js-check

# unit runs every suite that needs no control plane: the Go packages in the
# coverage scope and the browser shell's unit cases. The CLI smoke test and the
# acceptance suites are separate selections.
unit: js-unit
	$(GO) test $(COVERAGE_PKGS) -count=1

# smoke re-enters the real binary and serves the front on a loopback port. It
# needs no API server, but it exercises the process entry, so the `integration`
# build tag keeps it out of the unit selection.
smoke:
	$(GO) test -tags integration ./cmd/kos-dashboard -count=1

# test is the full local entry: unit suites, the CLI smoke, and the acceptance
# suites that need the pinned control plane.
test: unit smoke acceptance

# coverage reports repo-level line coverage of the production source this
# repository ships: the Go packages under cmd, internal and pkg, plus the 16
# browser shell modules the BFF serves. Test code and acceptance fixtures are
# not counted; a shell module no case loads counts as uncovered. The gate
# compares the unrounded covered/total lines, so 79.99% fails and exactly 80%
# passes. `make coverage` needs no envtest binaries.
COVERAGE_MIN ?= 80
COVERAGE_PROFILE ?= coverage.out
COVERAGE_JS_PROFILE ?= coverage-js.lcov
COVERAGE_PKGS := ./cmd/... ./internal/... ./pkg/...

coverage:
	COVERAGE_MIN="$(COVERAGE_MIN)" COVERAGE_PROFILE="$(COVERAGE_PROFILE)" \
	COVERAGE_JS_PROFILE="$(COVERAGE_JS_PROFILE)" GO="$(GO)" JS="$(JS)" \
	sh hack/coverage.sh

acceptance: envtest-assets js-acceptance
	KUBEBUILDER_ASSETS="$(ENVTEST_ASSETS)" $(GO) test ./tests/... -count=1 -v
	KUBEBUILDER_ASSETS="$(ENVTEST_ASSETS)" $(GO) test -tags envtest ./pkg/assetsreadback/... -count=1 -v

# acceptance-window-layout runs the four window-layout cases on their own; QA
# executes this one and reads its exit status, no arguments and no setup.
acceptance-window-layout: envtest-assets
	sh qa/acceptance.sh

# envtest-version is the only place the pinned control-plane version is written
# down: CI reads it for the cache key, so the two cannot drift apart.
envtest-version:
	@echo $(ENVTEST_K8S_VERSION)

# envtest-assets unpacks the pinned control plane only after the published
# sha512 matches. The stamp is written last, and only once both binaries are
# executable: a failed unpack leaves no ready marker, so the next run re-downloads.
envtest-assets:
	@set -e; \
	has_binaries() { \
		for b in $(ENVTEST_BINARIES); do [ -x "$(ENVTEST_ASSETS)/$$b" ] || return 1; done; \
	}; \
	if [ "$$(cat "$(ENVTEST_STAMP)" 2>/dev/null)" = "$(ENVTEST_K8S_VERSION)" ] && has_binaries; then \
		exit 0; \
	fi; \
	echo "downloading $(ENVTEST_URL)"; \
	tmp=$$(mktemp -d); \
	trap 'rm -rf "$$tmp"' EXIT; \
	curl -fsSL "$(ENVTEST_URL)" -o "$$tmp/$(ENVTEST_ARCHIVE)"; \
	curl -fsSL "$(ENVTEST_URL).sha512" -o "$$tmp/$(ENVTEST_ARCHIVE).sha512"; \
	want=$$(cut -d' ' -f1 "$$tmp/$(ENVTEST_ARCHIVE).sha512"); \
	got=$$($(SHA512SUM) "$$tmp/$(ENVTEST_ARCHIVE)" | cut -d' ' -f1); \
	if [ -z "$$want" ] || [ "$$want" != "$$got" ]; then \
		echo "sha512 mismatch for $(ENVTEST_ARCHIVE)" >&2; \
		exit 1; \
	fi; \
	rm -rf "$(ENVTEST_ASSETS)"; \
	mkdir -p "$(ENVTEST_ASSETS)"; \
	tar -xzf "$$tmp/$(ENVTEST_ARCHIVE)" -C "$(ENVTEST_ASSETS)" --strip-components=2 "controller-tools/envtest"; \
	if ! has_binaries; then \
		echo "envtest assets incomplete: $(ENVTEST_BINARIES) must be executable under $(ENVTEST_ASSETS)" >&2; \
		exit 1; \
	fi; \
	printf '%s\n' "$(ENVTEST_K8S_VERSION)" > "$(ENVTEST_STAMP)"

clean:
	rm -rf bin $(ARTIFACT_DIR)
