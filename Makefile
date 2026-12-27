# Makefile — VorPilot open core: Scout (the Kubernetes access server, cmd/) and the
# Desktop app (desktop/ + frontend/) in one module, vortilis.com/vorpilot. Builds
# for the machine it runs on; nothing is installed anywhere.
#
#   make scout           Scout binary for this machine → bin/scout
#   make run             build and run Scout (it reads its SCOUT_* environment)
#   make desktop         the Desktop app for this machine → desktop/build/bin/
#   make desktop-debug   the same with file logging (diagnostics, not for distribution)
#   make desktop-dev     the Desktop app in Wails dev mode (live reload)
#   make images          Server CE images (Scout, web UI) for this machine, built by Docker
#   make chart-check     lint and render the Server CE chart (deploy/chart; needs helm)
#   make ci-lint         lint the CI workflows (.github/) and shellcheck the scripts (Docker)
#   make test            Go tests;  make test-frontend   type-check, lint, vitest
#   make test-scripts    tests of the scripts/ tools (release-notes, upgrade-data, price-data)
#   make upgrade-data    refresh the support dates the upgrade check embeds (fetches endoflife.date)
#   make upgrade-data-eks  refresh the EKS add-on versions it embeds (needs AWS credentials)
#   make price-data      refresh the prices of cloud nodes it embeds (fetches github.com)
#   make webview2-setup  refresh the WebView2 bootstrapper of the Windows installer (fetches microsoft.com)
#   make bindings        the Wails bindings the frontend imports (frontend/wailsjs)
#   make vulncheck       known vulnerabilities in the Go code;  make audit-frontend   in the npm ones
#   make lint | lint-platform | boundary | proto | fmt | fmt-check | notices | clean | version
#
# Variables a distribution's build may set; a plain build needs none of them:
#   SCOUT_PKG      main package of the Scout binary (default ./cmd/scout)
#   GOTAGS         Go build tags of the Scout binary
#   EXTRA_LDFLAGS  linker flags added to Scout's (never echoed)
#   UPDATE_REPO    the Desktop app's release repository (owner/name); empty = no updates
#   PLATFORM       the Desktop app's target os/arch for `wails build` (default: this machine)
#   WAILS_FLAGS    extra `wails build` flags
#   IMAGE_PREFIX   registry path the image names start with, with its trailing slash
#                  (e.g. registry.example.com/team/; default: none, local images)
#
# The version is the nearest vX.Y.Z tag of this repository — one tag for Scout and
# the Desktop app. Go and the Wails CLI are pinned (scripts/go-toolchain).

.PHONY: scout run desktop desktop-debug desktop-dev _desktop-bundle images chart-check ci-lint bindings \
        test test-scripts upgrade-data upgrade-data-eks price-data webview2-setup test-coverage test-frontend boundary lint lint-platform vulncheck audit-frontend fmt fmt-check proto notices clean version

# Machine-specific settings, never committed (local.mk is gitignored): e.g.
#   export TMPDIR := /Volumes/External/tmp
# to keep the build's temporary files off a small system disk.
-include local.mk

VERSION ?= $(or $(patsubst v%,%,$(shell git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*' 2>/dev/null)),dev)
# The frontend build stamps the same version (vite.config.ts).
export VORP_APP_VERSION := $(VERSION)

# Pinned Go SDK and Wails CLI first on PATH (installed on first use, by the Go
# already on PATH). The assignment keeps the script's exit status, which a bare
# eval "$(…)" would drop: a failed install stops the build instead of letting it
# run on whatever go and wails PATH holds.
TOOLCHAIN := toolchain_env="$$(scripts/go-toolchain env)" && eval "$$toolchain_env" &&

# The frontend package embeds frontend/dist (frontend/assets.go), and the embed
# pattern must match a file for Go to compile it before the frontend was built
# (`go build ./...`, `go vet`, `go test`, Wails' binding generation). A
# placeholder is enough; the frontend build empties dist.
DIST_PLACEHOLDER := mkdir -p frontend/dist && { [ -n "$$(ls -A frontend/dist)" ] || touch frontend/dist/.placeholder; } &&

# --- Scout -------------------------------------------------------------------
SCOUT_PKG ?= ./cmd/scout
GOTAGS ?=
EXTRA_LDFLAGS ?=
LDFLAGS := -X vortilis.com/vorpilot/internal/version.Version=$(VERSION) $(EXTRA_LDFLAGS)
TAGFLAG = $(if $(GOTAGS),-tags $(GOTAGS),)

# Silent (@): echoing the command would print EXTRA_LDFLAGS into terminals and logs.
scout:
	@echo "Building scout $(VERSION)..."
	@$(DIST_PLACEHOLDER) $(TOOLCHAIN) go build -trimpath $(TAGFLAG) -ldflags "$(LDFLAGS)" -o bin/scout $(SCOUT_PKG)
	@echo "✓ bin/scout"

run: scout
	./bin/scout

# --- Desktop app -------------------------------------------------------------
UPDATE_REPO ?=
PLATFORM ?=
WAILS_FLAGS ?=
PLATFORM_ARG = $(if $(PLATFORM),-platform $(PLATFORM),)
# desktop/build/ldflags.sh is the one source of the app's linker flags, for this
# Makefile and for any other build of the app (a container build included). It
# runs in the recipe's shell, after the toolchain is on PATH, so that its error
# (an unknown mode, a universal macOS build) fails the build instead of leaving
# the flags empty. The target os/arch — PLATFORM's, or the pinned Go's own — gives
# a macOS build its fixed Mach-O UUID (see ldflags.sh).
DESKTOP_TARGET = os=$(or $(word 1,$(subst /, ,$(PLATFORM))),$$(go env GOOS)) && \
  arch=$(or $(word 2,$(subst /, ,$(PLATFORM))),$$(go env GOARCH)) &&
DESKTOP_LDFLAGS = VERSION=$(VERSION) UPDATE_REPO=$(UPDATE_REPO) BUILD_MODE=$(1) \
  TARGET_OS=$$os TARGET_ARCH=$$arch ./build/ldflags.sh
# Linux: the app links WebKitGTK 4.1, the only one current distributions ship;
# Wails looks for 4.0 unless built with the webkit2_41 tag.
DESKTOP_TAGS = $$( [ "$$os" = linux ] && echo "-tags webkit2_41" )

desktop:
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) $(DESKTOP_TARGET) cd desktop && flags="$$($(call DESKTOP_LDFLAGS,release))" && \
	  wails build $(PLATFORM_ARG) $(DESKTOP_TAGS) -trimpath $(WAILS_FLAGS) -ldflags "$$flags"
	@$(MAKE) -s _desktop-bundle
	@echo "✓ desktop/build/bin ($(VERSION), $(if $(UPDATE_REPO),updates from $(UPDATE_REPO),updates off))"

# File logging (~/Library/Logs/VorPilot/ on macOS), Scout at debug level, the
# frontend console captured — for diagnostics, NOT for distribution.
desktop-debug:
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) $(DESKTOP_TARGET) cd desktop && flags="$$($(call DESKTOP_LDFLAGS,debug))" && \
	  VITE_DEBUG_BUILD=true wails build $(PLATFORM_ARG) $(DESKTOP_TAGS) $(WAILS_FLAGS) -ldflags "$$flags"
	@$(MAKE) -s _desktop-bundle

# Wails dev mode bundles the app too, from Info.dev.plist, under its own bundle
# id (com.vortilis.vorpilot.dev): a dev run must not pass for the installed app
# in macOS privacy settings, WebKit data or LaunchServices.
desktop-dev:
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) $(DESKTOP_TARGET) cd desktop && flags="$$($(call DESKTOP_LDFLAGS,dev))" && \
	  wails dev $(DESKTOP_TAGS) -ldflags "$$flags"

# macOS only: Wails writes wails.json's productVersion into the bundle's plist, so
# the version is set after the build; then the WHOLE bundle is re-signed ad hoc.
# The Go linker's ad hoc signature seals only the Mach-O, never Info.plist or the
# resources, and the plist edit invalidates even that: such a bundle starts for
# the user who built it but is killed by AMFI for any other user. Last, the
# executable's Mach-O UUID must be the fixed one ldflags.sh gives (the Local
# Network permission is keyed on it): the build fails if the linker ignored -B.
_desktop-bundle:
	@app=desktop/build/bin/VorPilot.app; \
	if [ -f "$$app/Contents/Info.plist" ]; then \
	  /usr/libexec/PlistBuddy -c "Set :CFBundleVersion $(VERSION)" "$$app/Contents/Info.plist"; \
	  /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $(VERSION)" "$$app/Contents/Info.plist"; \
	  codesign --force --deep -s - -i com.vortilis.vorpilot "$$app"; \
	  exe="$$app/Contents/MacOS/$$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$$app/Contents/Info.plist")"; \
	  want=$$($(TOOLCHAIN) $(DESKTOP_TARGET) TARGET_ARCH=$$arch desktop/build/ldflags.sh uuid) || exit 1; \
	  got=$$(dwarfdump --uuid "$$exe" | awk '{print $$2}'); \
	  [ "$$got" = "$$want" ] || { echo "✗ $$exe: Mach-O UUID '$$got', expected $$want (desktop/build/ldflags.sh)"; exit 1; }; \
	fi

# The third-party notices manifest the app ships in its About panel. Not part of
# `desktop`: it needs the network (go-licenses resolves modules) and changes only
# when a dependency does; the generated file is committed, and a unit test fails
# when a direct dependency is missing from it. Needs go-licenses on PATH.
notices:
	@$(DIST_PLACEHOLDER) $(TOOLCHAIN) cd desktop && PATH="$$PATH:$$(go env GOPATH)/bin" node scripts/gen-notices.mjs

# --- Server CE images --------------------------------------------------------
# Both built from source inside Docker (build/docker/): the host needs Docker
# only, not Go or Node. The platform is the Docker engine's own; another one is
# DOCKER_DEFAULT_PLATFORM=linux/<arch>. The tag is the version.
IMAGE_PREFIX ?=
SCOUT_IMAGE := $(IMAGE_PREFIX)vorpilot-scout-ce:$(VERSION)
WEB_IMAGE := $(IMAGE_PREFIX)vorpilot-frontend-ce:$(VERSION)

images:
	docker build -f build/docker/Dockerfile.scout --build-arg VERSION=$(VERSION) -t $(SCOUT_IMAGE) .
	docker build -f build/docker/Dockerfile.web --build-arg VERSION=$(VERSION) -t $(WEB_IMAGE) .
	@echo "✓ $(SCOUT_IMAGE)  $(WEB_IMAGE)"

# The chart that installs them (deploy/chart, deploy/docs/server-ce.md): helm lint, the
# required values, and the resources each deploy/chart/ci/*-values.yaml renders.
chart-check:
	@deploy/chart/ci/check.sh

# The workflows that build and publish them (.github/workflows), with the
# shell of their steps (actionlint runs shellcheck), and the scripts next to
# them (shellcheck from the same image).
ci-lint:
	docker run --rm -v "$(CURDIR):/repo" -w /repo rhysd/actionlint:1.7.12 -color
	docker run --rm -v "$(CURDIR):/repo" -w /repo --entrypoint shellcheck rhysd/actionlint:1.7.12 \
	  .github/scripts/*.sh deploy/*.sh deploy/chart/ci/*.sh build/desktop/*/build.sh scripts/webview2-setup
	@echo "✓ the CI workflows and scripts lint"

# --- Checks ------------------------------------------------------------------
test:
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) go test ./...

# The release-notes tool CI uses for every release (scripts/release-notes) and
# the generators of embedded data (scripts/upgrade-data, scripts/price-data).
test-scripts:
	python3 -m unittest discover -s scripts -p 'test_*.py'

# The support dates of Kubernetes, EKS, GKE and AKS the upgrade check embeds
# (internal/core/upgrade/data/support.json), from endoflife.date. By hand, before
# a release; review the diff. The app never fetches them.
upgrade-data:
	scripts/upgrade-data generate

# The EKS add-ons' versions and the Kubernetes minors each runs on, which the
# upgrade check embeds (internal/core/upgrade/data/eks-addons.json), from
# `aws eks describe-addon-versions`: the AWS CLI with credentials from the
# environment (AWS_PROFILE, AWS_REGION). By hand, before a release; review the
# diff. The app never fetches them.
upgrade-data-eks:
	scripts/upgrade-data addons

# The public prices of cloud machines the Node groups tab embeds
# (internal/core/nodeprice/data), from open tables of OpenCost and Cyclenerd. By
# hand, before a release; it stops at prices that look wrong. The app never
# fetches them.
price-data:
	scripts/price-data

# Microsoft's WebView2 bootstrapper the Windows installer packs
# (desktop/build/windows/installer/webview2). By hand, before a release; it takes
# only a file Microsoft signed. A release build fetches nothing.
webview2-setup:
	scripts/webview2-setup

test-coverage:
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) go test -coverprofile=coverage.out ./...
	$(TOOLCHAIN) go tool cover -html=coverage.out -o coverage.html

# The frontend type-checks against the Wails bindings: made first when missing
# or older than the Desktop app's Go they come from.
test-frontend:
	@if [ ! -f frontend/wailsjs/go/models.ts ] || \
	   [ -n "$$(find desktop -name '*.go' -newer frontend/wailsjs/go/models.ts | head -1)" ]; then \
	  $(MAKE) -s bindings; fi
	cd frontend && npm run type-check && npm run lint && npm run test:run

# The Wails bindings (frontend/wailsjs, generated, gitignored) from the Desktop
# app's Go. Without cgo: generating them compiles no GTK, WebKit or Cocoa code,
# and gives the same files.
bindings:
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) cd desktop && CGO_ENABLED=0 wails generate module

# The core depends on nothing of an extension laid in at internal/enterprise:
# no core package, test or not, under the build tags the tree uses or an OS it
# is built for, pulls it in. `./...` never follows the overlay link; with the
# overlay laid such an import resolves and is listed, without it go list fails —
# so a failing go list fails the check, never passes it. An extension adds its
# own tags (BOUNDARY_TAGS). internal/boundary's tests pin the same at the
# source level.
BOUNDARY_TAGS ?= "" integration
BOUNDARY_OSES := darwin linux windows
boundary:
	@for os in $(BOUNDARY_OSES); do for tags in $(BOUNDARY_TAGS); do \
	  list=$$($(TOOLCHAIN) GOOS=$$os go list -deps -test -tags "$$tags" ./...) || { echo "✗ GOOS=$$os tags=[$$tags]: go list failed (an import of the extension without the overlay fails here too)"; exit 1; }; \
	  deps=$$(printf '%s\n' "$$list" | grep -E '^vortilis\.com/vorpilot/internal/enterprise(/| |$$)'); \
	  if [ -n "$$deps" ]; then echo "✗ GOOS=$$os tags=[$$tags]: the core depends on the extension:"; echo "$$deps"; exit 1; fi; \
	done; done; echo "✓ the core depends on nothing of the extension"

# golangci-lint (.golangci.yml) with the pinned Go on PATH, over the whole tree;
# CI runs it too (job test-go, .github/scripts/install-golangci-lint.sh).
lint:
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) golangci-lint run ./...

# Lint for another OS (CI: GOOS=darwin and GOOS=windows, CGO_ENABLED=0):
# golangci-lint over the packages whose Go files differ from linux's under the
# same CGO_ENABLED — the others give exactly the findings of `make lint` — and
# go vet over the whole tree, which catches a package that does not build there
# (its compile is cached, a full lint is not).
lint-platform:
	@case "$(GOOS)" in ""|linux) echo "✗ lint-platform: set GOOS to another OS (darwin, windows)"; exit 1;; esac
	@$(DIST_PLACEHOLDER) $(TOOLCHAIN) tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	  fmt='{{.Dir}} {{join .GoFiles ","}}' && \
	  GOOS=linux go list -f "$$fmt" ./... | sort > "$$tmp/linux" && \
	  go list -f "$$fmt" ./... | sort > "$$tmp/target" && \
	  pkgs=$$(comm -13 "$$tmp/linux" "$$tmp/target" | cut -d' ' -f1 | sed "s|^$(CURDIR)|.|") && \
	  go vet ./... && \
	  if [ -n "$$pkgs" ]; then echo "golangci-lint ($(GOOS)):" $$pkgs; golangci-lint run $$pkgs; \
	  else echo "no package differs from linux on $(GOOS)"; fi

# Known vulnerabilities in the Go dependencies and in the pinned Go's standard
# library, from vuln.go.dev: one our code can reach fails, one in a package we
# import but never call into is only listed (-show verbose). govulncheck is
# pinned and installed into .tools on first use through the module proxy, which
# checks it against the checksum database. GOOS picks the platform as for lint;
# CI runs linux, darwin and windows (job vulnerabilities). An extension checks its own
# packages (VULNCHECK_PKGS — ./... never follows the overlay link) and build
# tags (VULNCHECK_FLAGS).
GOVULNCHECK_VERSION := v1.10.0
GOVULNCHECK := $(CURDIR)/.tools/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck
VULNCHECK_PKGS ?= ./...
VULNCHECK_FLAGS ?=
vulncheck:
	@[ -x "$(GOVULNCHECK)" ] || { $(TOOLCHAIN) GOOS= GOARCH= GOFLAGS= GOBIN="$(dir $(GOVULNCHECK))" \
	  go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION); }
	$(DIST_PLACEHOLDER) $(TOOLCHAIN) "$(GOVULNCHECK)" $(VULNCHECK_FLAGS) $(VULNCHECK_PKGS)

# npm advisories for the frontend's production dependencies — what the app
# ships: high or critical fails. Reads package-lock.json only; CI runs it (job
# vulnerabilities).
audit-frontend:
	cd frontend && npm audit --omit=dev --audit-level=high

fmt:
	$(TOOLCHAIN) go fmt ./...

# The tree stays as the pinned Go's gofmt writes it (make fmt), test files
# included — golangci-lint skips those; CI runs it (job test-go).
fmt-check:
	@files=$$($(TOOLCHAIN) git ls-files -z --cached --others --exclude-standard '*.go' | xargs -0 gofmt -l) || exit 1; \
	if [ -n "$$files" ]; then echo "✗ not gofmt-formatted (make fmt):"; echo "$$files"; exit 1; fi; \
	echo "✓ the tree is gofmt-formatted"

proto:
	buf generate
	cd frontend && npm run proto:generate

clean:
	rm -rf bin/ desktop/build/bin

version:
	@echo $(VERSION)
