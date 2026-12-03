EXECUTABLE=senhub-agent
DIST_DIR=dist

# Per-platform build trees. The binary inside each is always named
# senhub-agent / senhub-agent.exe — no platform suffix in the file
# name itself (0.2.0+ convention). The platform-suffixed wrapper is
# the ZIP archive (see PACKAGING TARGETS).
LINUX_AMD64_DIR=$(DIST_DIR)/linux-amd64
LINUX_ARM64_DIR=$(DIST_DIR)/linux-arm64
WINDOWS_AMD64_DIR=$(DIST_DIR)/windows-amd64
DARWIN_AMD64_DIR=$(DIST_DIR)/darwin-amd64
DARWIN_ARM64_DIR=$(DIST_DIR)/darwin-arm64
LINUX_AMD64=$(LINUX_AMD64_DIR)/$(EXECUTABLE)
LINUX_ARM64=$(LINUX_ARM64_DIR)/$(EXECUTABLE)
WINDOWS=$(WINDOWS_AMD64_DIR)/$(EXECUTABLE).exe
# The console launcher ships beside the agent on Windows only. It is
# built for the GUI subsystem so a shortcut opens the console without
# allocating a terminal; see cmd/console-launcher.
CONSOLE_LAUNCHER=$(WINDOWS_AMD64_DIR)/senhub-console.exe
DARWIN=$(DARWIN_AMD64_DIR)/$(EXECUTABLE)
DARWIN_ARM64=$(DARWIN_ARM64_DIR)/$(EXECUTABLE)
# Version embedded in binaries.
#
# A build sitting exactly on a version tag takes that tag verbatim: that
# is a release, and its version string must stay clean for the updater
# and for the published artifacts.
#
# Anything else is a development build, named after the line it belongs
# to (the VERSION file) plus the commit it was built from:
# 0.5.5-dev.1234.gabc12345. It sorts above the previous release and below
# its own, which is the truth about what the binary contains.
#
# The line comes from a file rather than from `git describe` because
# release tags are not reachable from the development branch (they live
# on the release branch), so describe reports the last tag merged there —
# 0.5.2-beta while the code is well past 0.5.4. Deployed on a bench that
# made the fleet inventory read as a DOWNGRADE, and it matters more now
# that the agent publishes service.version onto the entity rail, where a
# wrong value is worse than none (#830, found in the 0.5.5 recette).
#
# Bump VERSION when a new cycle opens. Falls back to the old describe
# behaviour, then to 0.0.0-dev, when the file or the tags are missing
# (fresh clones, shallow CI checkouts).
VERSION_LINE=$(shell tr -d ' \n\r' < VERSION 2>/dev/null)
VERSION_EXACT=$(shell git describe --tags --exact-match --match '[0-9]*.[0-9]*.[0-9]*' 2>/dev/null)
VERSION_DEV=$(VERSION_LINE)-dev.$(shell git rev-list --count HEAD 2>/dev/null || echo 0).g$(shell git rev-parse --short=8 HEAD 2>/dev/null || echo unknown)
VERSION=$(strip $(or $(VERSION_EXACT),$(and $(VERSION_LINE),$(VERSION_DEV)),$(shell git describe --tags --abbrev=0 --match '[0-9]*.[0-9]*.[0-9]*' 2>/dev/null),0.0.0-dev))
COMMIT_HASH=$(shell git describe --tags --always --long --dirty)
# Commit of the open-core source being compiled. A build that checks the core
# out elsewhere (the enterprise edition) passes that checkout's commit:
# make build CORE_COMMIT=<short sha of the core checkout>
CORE_COMMIT ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
# Fourth field of the Windows file version (see build-windows): the commit
# count, so a later build of the same X.Y.Z carries a higher file version.
WINDOWS_BUILD_NUMBER ?= $(shell git rev-list --count HEAD 2>/dev/null || echo 0)
ENV ?= production
PRODUCTION_URL="https://eu-west-1.intake.senhub.io"
DEVELOPMENT_URL="https://eu-west-1.intake-dev.senhub.io"

# Package to set version variable
PACKAGE="senhub-agent.go/internal/agent/cliArgs"

# Derived from the last commit, not the wall clock: two builds of one commit
# stamp the same time (reproducible binaries and packages). SOURCE_DATE_EPOCH
# is the reproducible-builds.org variable nFPM reads for file mtimes.
SOURCE_DATE_EPOCH ?= $(shell git log -1 --format=%ct 2>/dev/null || echo 0)
BUILD_TIME=$(shell TZ=UTC git log -1 --format=%cd --date=format-local:%FT%T%z 2>/dev/null || echo unknown)
GO_VERSION=$(shell go version | cut -d' ' -f3)
COVERAGE_FILE=coverage.out

# Couleurs pour l'affichage
GREEN=\033[0;32m
YELLOW=\033[0;33m
RED=\033[0;31m
NC=\033[0m # No Color

# UPDATE_SIGNING_PUBKEY: minisign public key embedded in the binary for
# self-update artifact verification (#266). Empty = the build refuses to
# self-update (fail-closed). The release pipeline injects the production
# key; local/dev builds normally leave it empty.
UPDATE_SIGNING_PUBKEY ?=

# The eBPF helper (Linux only, see cmd/senhub-ebpf) ships next to the agent.
EBPF_HELPER=senhub-ebpf
EBPF_LDFLAGS=-s -w -X 'main.version=$(VERSION)'

# Update ldflags to include this information
LDFLAGS=-s -w \
    -X '${PACKAGE}.Version=$(VERSION)' \
    -X '${PACKAGE}.CommitHash=$(COMMIT_HASH)' \
    -X '${PACKAGE}.CoreCommit=$(CORE_COMMIT)' \
    -X '${PACKAGE}.BuildTime=$(BUILD_TIME)' \
    -X '${PACKAGE}.GoVersion=$(GO_VERSION)' \
    -X '${PACKAGE}.Env=${ENV}' \
    -X '${PACKAGE}.ProductionURL=${PRODUCTION_URL}' \
    -X '${PACKAGE}.DevelopmentURL=${DEVELOPMENT_URL}' \
    -X 'senhub-agent.go/internal/agent/services/auto_update.signingPublicKey=$(UPDATE_SIGNING_PUBKEY)'

# ========================================
# VERSION MANAGEMENT
# ========================================

version-info:
		@echo "Version:    $(VERSION)"
		@echo "Commit:     $(COMMIT_HASH)"
		@echo "Core:       $(CORE_COMMIT)"
		@echo "Build time: $(BUILD_TIME)"
		@echo "Go version: $(GO_VERSION)"
		@echo "Env:        $(ENV)"

check-version:
		@if [ "$(VERSION)" = "" ]; then \
			echo "ERROR: No version tag found" >&2; \
			exit 1; \
		fi

# Version tags are NOT managed from this repo. Release tags (X.Y.Z and
# X.Y.Z-beta.N, no v prefix) live on senhub-agent-enterprise, whose
# workflows build and publish the releases; see the release-manager
# flow in that repo. The old bump-version/delete-version targets were
# removed: they created v-prefixed tags (which no workflow matches)
# and auto-pushed them (#283).

# ========================================
# BUILD TARGETS
# ========================================

# Create dist directory
create-dist:
	@mkdir -p $(DIST_DIR)

# Build the application
all: create-dist build test ## Build all binaries and run tests

build: build-windows build-linux build-darwin ## Build binaries
	@echo version: $(VERSION) - commit: $(COMMIT_HASH)

# CGO_ENABLED=0 on every target, matching what the release workflow
# already does explicitly. Without it these targets only produce a static
# binary by accident of the machine: cross-compiling disables cgo on its
# own, so a developer on macOS gets static, and the same command on a
# Linux workstation with a C toolchain gets DYNAMIC. That difference is
# invisible until the binary meets a musl container, where the failure
# reads "no such file or directory" — the missing interpreter, not a
# missing file. Local builds must be the same shape as shipped ones.
#
# Both Windows exes carry a VERSIONINFO resource (file/product version,
# company, product, icon). Without it Windows Installer sees an
# unversioned file and an MSI of a newer build of the same X.Y.Z keeps
# the exe already installed (#1002). The .syso files are generated per
# build and removed afterwards, so a stale one never stamps a later build.
build-windows: create-dist ## Build for Windows
		@mkdir -p $(WINDOWS_AMD64_DIR)
		@export BUILD_NUMBER=$(WINDOWS_BUILD_NUMBER); \
		trap 'rm -f cmd/agent/rsrc_windows_amd64.syso cmd/console-launcher/rsrc_windows_amd64.syso' EXIT; \
		./packaging/windows/embed-version-resource.sh "$(VERSION)" cmd/agent senhub-agent.exe "SenHub Agent" && \
		./packaging/windows/embed-version-resource.sh "$(VERSION)" cmd/console-launcher senhub-console.exe "SenHub Agent console launcher" && \
		env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o $(WINDOWS) -ldflags="$(LDFLAGS)" ./cmd/agent/ && \
		env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o $(CONSOLE_LAUNCHER) -ldflags="$(LDFLAGS) -H windowsgui" ./cmd/console-launcher/
		@$(MAKE) --no-print-directory verify-windows-version

verify-windows-version: ## Fail if a Windows exe lacks its version resource or carries the wrong version
		@for f in $(WINDOWS) $(CONSOLE_LAUNCHER); do \
			go run ./packaging/windows/winversion verify -exe "$$f" -version "$(VERSION)" -build $(WINDOWS_BUILD_NUMBER) || exit 1; \
		done

build-linux: create-dist ## Build for Linux
		@mkdir -p $(LINUX_AMD64_DIR) $(LINUX_ARM64_DIR)
		@env CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o $(LINUX_AMD64) -ldflags="$(LDFLAGS)" ./cmd/agent/
		@env CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o $(LINUX_ARM64) -ldflags="$(LDFLAGS)" ./cmd/agent/
		@env CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o $(LINUX_AMD64_DIR)/$(EBPF_HELPER) -ldflags="$(EBPF_LDFLAGS)" ./cmd/senhub-ebpf/
		@env CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o $(LINUX_ARM64_DIR)/$(EBPF_HELPER) -ldflags="$(EBPF_LDFLAGS)" ./cmd/senhub-ebpf/
		@$(MAKE) --no-print-directory verify-static

build-darwin: create-dist ## Build for Darwin (macOS)
		@mkdir -p $(DARWIN_AMD64_DIR) $(DARWIN_ARM64_DIR)
		@env CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -o $(DARWIN) -ldflags="$(LDFLAGS)" ./cmd/agent/
		@env CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o $(DARWIN_ARM64) -ldflags="$(LDFLAGS)" ./cmd/agent/

verify-static: ## Fail if a linux binary carries an ELF interpreter (would not run on musl/scratch)
		@for f in $(LINUX_AMD64) $(LINUX_ARM64) $(LINUX_AMD64_DIR)/$(EBPF_HELPER) $(LINUX_ARM64_DIR)/$(EBPF_HELPER); do \
			if [ -f "$$f" ] && head -c 4096 "$$f" | grep -qa "/ld-linux\|/ld-musl"; then \
				echo "ERROR: $$f is dynamically linked — it will not run on Alpine, scratch or distroless."; \
				echo "       Build with CGO_ENABLED=0."; \
				exit 1; \
			fi; \
		done
		@echo "linux binaries are statically linked"

# ========================================
# PACKAGING TARGETS
# ========================================

# Create ZIP packages for all platforms. Each ZIP holds a single
# file — senhub-agent / senhub-agent.exe (no platform suffix inside).
# Pre-0.2.0 the ZIP held a suffixed binary (senhub-agent_linux_amd64);
# the wrapper now carries the platform identity, the binary inside is
# always the same name.
package: build ## Create ZIP packages for all platforms
	@echo "$(GREEN)📦 Creating ZIP packages...$(NC)"
	@cd $(WINDOWS_AMD64_DIR) && zip -9 ../$(EXECUTABLE)-windows-amd64.zip $(EXECUTABLE).exe senhub-console.exe
	@cd $(LINUX_AMD64_DIR)   && zip -9 ../$(EXECUTABLE)-linux-amd64.zip   $(EXECUTABLE)
	@cd $(LINUX_ARM64_DIR)   && zip -9 ../$(EXECUTABLE)-linux-arm64.zip   $(EXECUTABLE)
	@cd $(DARWIN_AMD64_DIR)  && zip -9 ../$(EXECUTABLE)-darwin-amd64.zip  $(EXECUTABLE)
	@cd $(DARWIN_ARM64_DIR)  && zip -9 ../$(EXECUTABLE)-darwin-arm64.zip  $(EXECUTABLE)
	@echo "$(GREEN)✅ ZIP packages created in $(DIST_DIR)/$(NC)"
	@ls -la $(DIST_DIR)/*.zip

package-windows: build-windows ## Create ZIP package for Windows
	@echo "$(GREEN)📦 Creating Windows ZIP package...$(NC)"
	@cd $(WINDOWS_AMD64_DIR) && zip -9 ../$(EXECUTABLE)-windows-amd64.zip $(EXECUTABLE).exe senhub-console.exe
	@echo "$(GREEN)✅ Windows ZIP package created: $(DIST_DIR)/$(EXECUTABLE)-windows-amd64.zip$(NC)"

# Build a Windows MSI from the staged Windows binary using WiX v4.
# Requires the `wix` dotnet tool + the WixToolset.Util.wixext extension
# (see docs/deployment/windows-msi.md). CI builds the canonical signed
# MSI via .github/workflows/windows-msi.yml; this target is for local
# unsigned test builds.
package-windows-msi: build-windows ## Build Windows MSI (requires WiX v4 `wix` tool)
	@command -v wix >/dev/null 2>&1 || { echo "$(RED)wix tool not found. Install: dotnet tool install --global wix --version '4.*'$(NC)"; exit 1; }
	@echo "$(GREEN)📦 Building Windows MSI (version $(VERSION))...$(NC)"
	@wix build packaging/windows/senhub-agent.wxs \
		-d Version="$(shell echo $(VERSION) | sed -E 's/^v?([0-9]+\.[0-9]+\.[0-9]+).*/\1/')" \
		-d BinDir="$(WINDOWS_AMD64_DIR)" \
		-arch x64 \
		-ext WixToolset.Util.wixext \
		-ext WixToolset.UI.wixext \
		-out "$(DIST_DIR)/$(EXECUTABLE)-$(VERSION)-amd64.msi"
	@echo "$(GREEN)✅ Windows MSI created: $(DIST_DIR)/$(EXECUTABLE)-$(VERSION)-amd64.msi$(NC)"

package-linux: build-linux ## Create ZIP packages for Linux
	@echo "$(GREEN)📦 Creating Linux ZIP packages...$(NC)"
	@cd $(LINUX_AMD64_DIR) && zip -9 ../$(EXECUTABLE)-linux-amd64.zip $(EXECUTABLE)
	@cd $(LINUX_ARM64_DIR) && zip -9 ../$(EXECUTABLE)-linux-arm64.zip $(EXECUTABLE)
	@echo "$(GREEN)✅ Linux ZIP packages created$(NC)"

# Linux .deb / .rpm packages (nFPM, pinned image). Local build only: no
# signing, no repository. Output: dist/packages/.
#
#   make packages EDITION=oss                    senhub-agent-oss, built from
#                                                this repository's binaries
#   make packages EDITION=oss BINARY_DIR=<dir>  senhub-agent-oss, from given
#                                                OSS binaries (no rebuild)
#   make packages EDITION=full BINARY_DIR=<dir>  senhub-agent, from the binaries
#                                                the enterprise build supplies
#                                                (<dir>/linux-amd64/senhub-agent,
#                                                 <dir>/linux-arm64/senhub-agent)
#
# The editions install the same files and the same service: each declares
# Conflicts/Replaces/Provides on the other (.deb: switching is one install command;
# .rpm: Conflicts/Provides only, switching is `dnf swap` or `zypper install
# --force-resolution`).
NFPM_IMAGE ?= goreleaser/nfpm:v2.41.1
PACKAGE_ARCHES ?= amd64 arm64
PACKAGES_DIR=$(DIST_DIR)/packages
EDITION ?= oss
# Package form of VERSION: the first hyphen becomes a tilde (0.6.2-beta.1 ->
# 0.6.2~beta.1) so a prerelease sorts before its release in dpkg and rpm.
PKG_VERSION=$(shell echo "$(VERSION)" | sed "s/-/~/")
BINARY_DIR ?= $(DIST_DIR)
ifeq ($(EDITION),oss)
PKG_NAME=senhub-agent-oss
PKG_OTHER=senhub-agent
PKG_LICENSE=Apache-2.0
PKG_EDITION_LABEL=open-source edition
PKG_COPYRIGHT_FILE=packaging/nfpm/legal/copyright-oss
PKG_LICENSE_FILE=LICENSE
else ifeq ($(EDITION),full)
PKG_NAME=senhub-agent
PKG_OTHER=senhub-agent-oss
PKG_LICENSE=LicenseRef-SenHub-Commercial
PKG_EDITION_LABEL=full edition
PKG_COPYRIGHT_FILE=packaging/nfpm/legal/copyright-full
PKG_LICENSE_FILE=packaging/nfpm/legal/LICENSE-full
endif

package-version: ## Print the package form of VERSION (0.6.2-beta.1 -> 0.6.2~beta.1)
	@echo $(PKG_VERSION)

packages: $(if $(and $(filter oss,$(EDITION)),$(filter $(DIST_DIR),$(BINARY_DIR))),build-linux) ## Build the .deb and .rpm of one EDITION (oss|full), amd64 and arm64, into dist/packages/
	@test -n "$(PKG_NAME)" || { echo "$(RED)EDITION must be oss or full$(NC)"; exit 1; }
	@echo "$(GREEN)📦 Building $(PKG_NAME) .deb/.rpm packages (version $(VERSION), SOURCE_DATE_EPOCH $(SOURCE_DATE_EPOCH))...$(NC)"
	@mkdir -p $(PACKAGES_DIR)/stage
	@# The packaged unit is the canonical one with ExecStart pointing at /usr/bin:
	@# a distro package must not write under /usr/local (see app/managed_binary.go).
	@sed 's|^ExecStart=/usr/local/bin/|ExecStart=/usr/bin/|' packaging/systemd/senhub-agent.service > $(PACKAGES_DIR)/stage/senhub-agent.service
	@grep -q '^ExecStart=/usr/bin/senhub-agent ' $(PACKAGES_DIR)/stage/senhub-agent.service || { echo "$(RED)unit ExecStart rewrite failed$(NC)"; exit 1; }
	@sed 's|^ExecStart=/usr/local/bin/|ExecStart=/usr/bin/|' packaging/systemd/senhub-ebpf.service > $(PACKAGES_DIR)/stage/senhub-ebpf.service
	@grep -q '^ExecStart=/usr/bin/senhub-ebpf$$' $(PACKAGES_DIR)/stage/senhub-ebpf.service || { echo "$(RED)eBPF unit ExecStart rewrite failed$(NC)"; exit 1; }
	@# Generated per build, from the commit (not the clock): the man page and the
	@# changelog nFPM turns into /usr/share/doc/.../changelog and the rpm changelog.
	@gzip -9n < packaging/nfpm/senhub-agent.1 > $(PACKAGES_DIR)/stage/senhub-agent.1.gz
	@printf '%s (%s-1) unstable; urgency=medium\n\n  * Release %s. Release notes: https://agent.senhub.io/\n\n -- Sensor Factory <support@senhub.io>  %s\n' \
		"$(PKG_NAME)" "$(PKG_VERSION)" "$(VERSION)" "$$(git log -1 --format=%cD)" | gzip -9n > $(PACKAGES_DIR)/stage/changelog.Debian.gz
	@printf -- '- semver: %s\n  date: %s\n  packager: Sensor Factory <support@senhub.io>\n  changes:\n    - note: "Release %s. Release notes: https://agent.senhub.io/"\n' \
		"$(PKG_VERSION)-1" "$$(TZ=UTC git log -1 --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ)" "$(VERSION)" > $(PACKAGES_DIR)/stage/changelog.yaml
	@# nFPM does not expand environment variables in the license and changelog fields.
	@sed -e 's|$${PKG_LICENSE}|$(PKG_LICENSE)|' -e 's|$${STAGE}/changelog.yaml|$(PACKAGES_DIR)/stage/changelog.yaml|' packaging/nfpm/nfpm.yaml > $(PACKAGES_DIR)/stage/nfpm-full.yaml
	@grep -v '^changelog:' $(PACKAGES_DIR)/stage/nfpm-full.yaml > $(PACKAGES_DIR)/stage/nfpm-deb.yaml
	@# rpm: Conflicts and Provides, no Obsoletes (the Fedora pattern for exclusive
	@# alternatives). With Obsoletes, `dnf install senhub-agent-oss` installs the
	@# obsoleting full edition; switching is an explicit swap instead.
	@sed '/^replaces:/,+1d' $(PACKAGES_DIR)/stage/nfpm-full.yaml > $(PACKAGES_DIR)/stage/nfpm-rpm.yaml
	@for arch in $(PACKAGE_ARCHES); do \
		case $$arch in amd64) rpmarch=x86_64;; arm64) rpmarch=aarch64;; esac; \
		bin=$(BINARY_DIR)/linux-$$arch/$(EXECUTABLE); \
		test -f $$bin || { echo "$(RED)missing $$bin$(NC)"; exit 1; }; \
		ebpfbin=/binaries/linux-$$arch/$(EBPF_HELPER); \
		if [ ! -f $(BINARY_DIR)/linux-$$arch/$(EBPF_HELPER) ]; then \
			ebpfbin=$(PACKAGES_DIR)/stage/$(EBPF_HELPER)-$$arch; \
			env CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -o $$ebpfbin -ldflags="$(EBPF_LDFLAGS)" ./cmd/senhub-ebpf/ || exit 1; \
		fi; \
		for fmt in deb rpm; do \
			if [ $$fmt = deb ]; then out=$(PACKAGES_DIR)/$(PKG_NAME)_$(PKG_VERSION)-1_$$arch.deb; \
			else out=$(PACKAGES_DIR)/$(PKG_NAME)-$(PKG_VERSION)-1.$$rpmarch.rpm; fi; \
			docker run --rm --hostname senhub-packages -v "$(CURDIR)":/work -v "$(abspath $(BINARY_DIR))":/binaries:ro -w /work \
				-e VERSION="$(VERSION)" -e ARCH=$$arch \
				-e SOURCE_DATE_EPOCH=$(SOURCE_DATE_EPOCH) \
				-e PKG_NAME=$(PKG_NAME) -e PKG_OTHER=$(PKG_OTHER) \
				-e PKG_EDITION_LABEL="$(PKG_EDITION_LABEL)" \
				-e PKG_COPYRIGHT_FILE=$(PKG_COPYRIGHT_FILE) -e PKG_LICENSE_FILE=$(PKG_LICENSE_FILE) \
				-e STAGE=$(PACKAGES_DIR)/stage \
				-e BIN=/binaries/linux-$$arch/$(EXECUTABLE) \
				-e UNIT=$(PACKAGES_DIR)/stage/senhub-agent.service \
				-e EBPF_BIN=$$ebpfbin -e EBPF_UNIT=$(PACKAGES_DIR)/stage/senhub-ebpf.service \
				$(NFPM_IMAGE) package -f $(PACKAGES_DIR)/stage/nfpm-$$fmt.yaml -p $$fmt -t $$out || exit 1; \
		done; \
	done
	@ls -la $(PACKAGES_DIR)/$(PKG_NAME)[_-]*

package-darwin: build-darwin ## Create ZIP package for macOS
	@echo "$(GREEN)📦 Creating macOS ZIP packages...$(NC)"
	@cd $(DARWIN_AMD64_DIR) && zip -9 ../$(EXECUTABLE)-darwin-amd64.zip $(EXECUTABLE)
	@cd $(DARWIN_ARM64_DIR) && zip -9 ../$(EXECUTABLE)-darwin-arm64.zip $(EXECUTABLE)
	@echo "$(GREEN)✅ macOS ZIP packages created$(NC)"

install: ## Install the application
	@./scripts/setup

# ========================================
# DEVELOPMENT TARGETS
# ========================================

# Run the application
run:
	@go run cmd/agent/main.go

# Live Reload (development tool)
watch: clean
	@if command -v air > /dev/null; then \
            air -c .air.toml; \
            echo "Watching...";\
        else \
            read -p "Go's 'air' is not installed on your machine. Do you want to install it? [Y/n] " choice; \
            if [ "$$choice" != "n" ] && [ "$$choice" != "N" ]; then \
                go install github.com/air-verse/air@latest; \
                air; \
                echo "Watching...";\
            else \
                echo "You chose not to install air. Exiting..."; \
                exit 1; \
            fi; \
        fi

# ========================================
# TESTING & QUALITY TARGETS
# ========================================

# Test the application (original)
test: test-entrypoint test-release-manifest test-set-version
	@echo "Testing..."
	@go test ./... -v

check-version-pins: ## Fail when a pinned version disagrees with the VERSION file
	@scripts/check-version-consistency.sh

set-version: ## Rewrite VERSION and every pinned version: make set-version V=0.6.4
	@test -n "$(V)" || { echo "usage: make set-version V=X.Y.Z" >&2; exit 2; }
	@scripts/check-version-consistency.sh --set "$(V)"

test-set-version: ## Check that set-version rewrites every pin, on a temporary copy of the tree
	@scripts/test-set-version.sh

test-entrypoint: ## Check the container entrypoint's identity resolution (no daemon needed)
	@echo "Testing the container entrypoint..."
	@sh packaging/docker/entrypoint_test.sh

# The chart is checked with helm alone: lint, then a render of every
# values file under ci/ (the ServiceMonitor CRD is declared so its
# template renders). Nothing is installed and no cluster is contacted:
# `helm template` never reads one. Not part of `test`, since helm is not
# a build dependency of the agent.
HELM ?= helm
CHART_DIR = charts/senhub-agent
helm-lint: ## Lint and render the Helm chart with its default and ci/ values
	@command -v $(HELM) >/dev/null 2>&1 || { echo "helm not found: install Helm 3.8+ or set HELM=/path/to/helm" >&2; exit 1; }
	@$(HELM) lint --strict $(CHART_DIR)
	@$(HELM) template senhub-agent $(CHART_DIR) >/dev/null
	@for f in $(CHART_DIR)/ci/*.yaml; do \
		echo "==> $$f"; \
		$(HELM) lint --strict --quiet $(CHART_DIR) -f $$f || exit 1; \
		$(HELM) template senhub-agent $(CHART_DIR) -f $$f \
			--api-versions monitoring.coreos.com/v1/ServiceMonitor >/dev/null || exit 1; \
	done
	@$(HELM) template senhub-agent $(CHART_DIR) -f $(CHART_DIR)/ci/daemonset-values.yaml | grep -q 'add: \["CHOWN", "FOWNER"\]' \
		|| { echo "helm chart: the state-owner init container must hold CAP_CHOWN and CAP_FOWNER" >&2; exit 1; }
	@$(HELM) template senhub-agent $(CHART_DIR) -f $(CHART_DIR)/ci/tls-values.yaml | grep -q 'scheme: HTTPS' \
		|| { echo "helm chart: with TLS on the HTTP output the kubelet probes must use HTTPS" >&2; exit 1; }
	@! $(HELM) template senhub-agent $(CHART_DIR) | grep -q 'scheme: HTTPS' \
		|| { echo "helm chart: without TLS the kubelet probes must stay HTTP" >&2; exit 1; }
	@$(HELM) template senhub-agent $(CHART_DIR) -f $(CHART_DIR)/ci/daemonset-values.yaml | grep -q 'value: "127.0.0.1"' \
		|| { echo "helm chart: a DaemonSet must listen on the loopback by default" >&2; exit 1; }
	@$(HELM) template senhub-agent $(CHART_DIR) --set hostMonitoring.enabled=false | grep -q 'value: "0.0.0.0"' \
		|| { echo "helm chart: a Deployment must keep listening on every address" >&2; exit 1; }
	@echo "helm chart: lint and render OK"

test-release-manifest: ## Check the release manifest generator against the real 0.6.2-beta.1 and 0.6.1 release JSON (needs jq)
	@echo "Testing the release manifest generator..."
	@bash packaging/release/test-manifest.sh

# The commercial probes register their schemas in senhub-agent-enterprise,
# which this module never links, so this target regenerates the pages of the
# probes compiled here only. The other half runs the same generator from
# that module, against this checkout:
#   GOWORK=off UPDATE_DOCS=1 go test ./probes/specguard/ \
#       -run TestProbePagesCarryTheirSchema -count=1
third-party-notices: ## Regenerate THIRD-PARTY-NOTICES.md from the build's dependency graph
	@python3 scripts/third-party-notices.py

test-zabbix-import: ## Import every generated Zabbix template into the server named by ZABBIX_URL (+ ZABBIX_API_TOKEN, or ZABBIX_USER/ZABBIX_PASSWORD)
	@test -n "$(ZABBIX_URL)" || (echo "ZABBIX_URL is not set"; exit 2)
	@go test ./app/ -run TestEveryTemplateImportsIntoALiveZabbix -count=1 -v 2>&1 | grep -E "imported|refused|Zabbix|^(ok|FAIL|---)"

test-oracle: ## Run the oracle probe integration suite against a throwaway Oracle container (needs docker; ORACLE_IMAGE selects the release)
	@bash internal/agent/probes/oracle/testdata/run-integration.sh

docs-metrics: ## Regenerate the metric reference of the probe pages from their definitions
	@echo "Regenerating the probe metric references..."
	@UPDATE_DOCS=1 go test ./internal/docsmetrics/ -run TestProbePagesCarryTheirMetricReference -count=1
	@echo "Done. Review the diff before committing."

docs-params: ## Regenerate the parameter tables of the probe pages from their schemas
	@echo "Regenerating the probe parameter tables..."
	@UPDATE_DOCS=1 go test ./internal/agent/probes/ -run TestProbePagesCarryTheirSchema -count=1
	@echo "Done. Review the diff before committing."
	@echo "Commercial probe pages are generated from senhub-agent-enterprise; see the comment above this target."

probesdk-api: ## Regenerate the committed snapshot of the probesdk API (probesdk/api.txt)
	@echo "Regenerating the probesdk API snapshot..."
	@UPDATE_GOLDEN=1 go test ./probesdk/ -run TestAPISnapshot -count=1
	@echo "Done. Review the diff before committing: the enterprise repository builds against this surface."

# Pinned: the promtool shipped in this image is what the rules are validated with.
PROMTOOL_IMAGE ?= prom/prometheus:v2.55.1

check-alerts: ## Validate the vmalert starter rules with promtool (needs docker)
	@command -v docker >/dev/null || { echo "docker is required"; exit 1; }
	@for f in packs/alerts/vmalert/*.rules.yml; do \
		out=$$(docker run --rm -i --entrypoint promtool $(PROMTOOL_IMAGE) check rules /dev/stdin < $$f 2>&1) \
			&& echo "ok   $$f: $$(echo "$$out" | grep -o '[0-9]* rules found')" \
			|| { echo "FAIL $$f"; echo "$$out"; exit 1; }; \
	done

test-mysql: ## Run the mysql probe integration suite against throwaway MySQL and MariaDB containers (needs docker; MYSQL_IMAGES selects the images)
	@bash internal/agent/probes/mysql/testdata/run-integration.sh

test-postgresql: ## Run the postgresql probe integration suite against a throwaway PostgreSQL container (needs docker; POSTGRESQL_IMAGE selects the release)
	@bash internal/agent/probes/postgresql/testdata/run-integration.sh

test-database: test-mysql test-postgresql ## Run every database probe integration suite (mysql, postgresql)

# Boot smoke tests — build the agent binary, exec it against shipped
# example configs to catch bring-up regressions (linker errors, config
# schema breakage, platform-gated probe drift). Gated behind the
# `boot_smoke` build tag so the inner `go build` invoked by the test
# doesn't contend with the outer `make test` / `make test-race` build
# cache. Wired into CI as a dedicated job; should take ~10s.
boot-smoke: ## Boot smoke tests against example configs
	@echo "$(GREEN)🚀 Running boot smoke tests...$(NC)"
	@go test -tags=boot_smoke -v ./cmd/agent/...
	@echo "$(GREEN)✅ Boot smoke tests done$(NC)"

# NEW: Test avec détection de race conditions
test-race: ## Test avec détection de race conditions
	@echo "$(GREEN)🏃‍♂️ Tests avec détection de race conditions...$(NC)"
	@GOMAXPROCS=4 scripts/race-lock.sh go test -race -p 2 ./...
	@echo "$(GREEN)✅ Tests race terminés$(NC)"

# NEW: Tests de performance
benchmark: ## Tests de performance
	@echo "$(GREEN)⚡ Tests de performance...$(NC)"
	@go test -bench=. -benchmem ./...
	@echo "$(GREEN)✅ Benchmarks terminés$(NC)"

# NEW: Rapport de couverture
coverage: ## Rapport de couverture de tests
	@echo "$(GREEN)📊 Génération du rapport de couverture...$(NC)"
	@go test -coverprofile=$(COVERAGE_FILE) ./...
	@go tool cover -html=$(COVERAGE_FILE) -o coverage.html
	@echo "$(GREEN)✅ Rapport généré: coverage.html$(NC)"
	@echo "$(YELLOW)📈 Résumé de la couverture:$(NC)"
	@go tool cover -func=$(COVERAGE_FILE) | tail -1

# NEW: Analyse de qualité du code
lint: ## Analyse de qualité du code (golangci-lint)
	@echo "$(GREEN)🔍 Analyse de qualité du code...$(NC)"
	@command -v golangci-lint >/dev/null 2>&1 || { \
		echo "$(RED)❌ golangci-lint non installé. Exécutez 'make install-tools'$(NC)"; \
		exit 1; \
	}
	@golangci-lint run --timeout=10m
	@echo "$(GREEN)✅ Analyse lint terminée$(NC)"

# NEW: Correction automatique des problèmes
lint-fix: ## Corrige automatiquement les problèmes de style
	@echo "$(GREEN)🔧 Correction automatique des problèmes...$(NC)"
	@go fmt ./...
	@command -v golangci-lint >/dev/null 2>&1 && golangci-lint run --fix --timeout=5m || echo "$(YELLOW)⚠️ golangci-lint non disponible$(NC)"
	@echo "$(GREEN)✅ Corrections appliquées$(NC)"

# NEW: Audit de sécurité
security: ## Audit de sécurité (gosec + govulncheck)
	@echo "$(GREEN)🛡️ Audit de sécurité...$(NC)"
	@command -v govulncheck >/dev/null 2>&1 || { \
		echo "$(RED)❌ govulncheck non installé. Exécutez 'make install-tools'$(NC)"; \
		exit 1; \
	}
	@if command -v gosec >/dev/null 2>&1; then \
		echo "$(YELLOW)🔒 Analyse gosec...$(NC)"; \
		gosec ./...; \
	else \
		echo "$(YELLOW)⚠️ gosec non installé - ignoré$(NC)"; \
	fi
	@echo "$(YELLOW)🔍 Vérification des vulnérabilités...$(NC)"
	@govulncheck ./...
	@echo "$(GREEN)✅ Audit de sécurité terminé$(NC)"

# NEW: Installation des outils de qualité
install-tools: ## Installe tous les outils de qualité
	@echo "$(GREEN)📦 Installation des outils de développement...$(NC)"
	@echo "$(YELLOW)Installing golangci-lint...$(NC)"
	@go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
	@echo "$(YELLOW)Skipping gosec (repository issue)...$(NC)"
	@echo "$(YELLOW)Note: Install gosec manually with: go install github.com/securecodewarrior/gosec/v2/cmd/gosec@latest$(NC)"
	@echo "$(YELLOW)Installing govulncheck...$(NC)"
	@go install golang.org/x/vuln/cmd/govulncheck@latest
	@echo "$(YELLOW)Installing staticcheck...$(NC)"
	@go install honnef.co/go/tools/cmd/staticcheck@latest
	@echo "$(GREEN)✅ Tous les outils sont installés$(NC)"

# NEW: Vérification complète avant commit
pre-commit: lint-fix test-race lint ## Vérifications avant commit
	@echo "$(GREEN)✅ Prêt pour le commit !$(NC)"

# NEW: Vérification complète pour CI/CD
quality-check: lint test-race security ## Vérification complète de qualité
	@echo "$(GREEN)🎉 CONTRÔLES DE QUALITÉ RÉUSSIS ! 🎉$(NC)"
	@echo "$(GREEN)✅ Tests + race conditions: OK$(NC)"
	@echo "$(GREEN)✅ Qualité du code: OK$(NC)"
	@echo "$(GREEN)✅ Sécurité: OK$(NC)"

# NEW: Release avec contrôles de qualité
release: quality-check build ## Prépare une release avec contrôles qualité
	@echo "$(GREEN)🚀 Release prête avec contrôles de qualité validés$(NC)"

# ========================================
# UTILITY TARGETS
# ========================================

test-vars:
	@echo "Build variables:"
	@echo "  PACKAGE:          ${PACKAGE}"
	@echo "  PRODUCTION_URL:   ${PRODUCTION_URL}"
	@echo "  DEVELOPMENT_URL:  ${DEVELOPMENT_URL}"
	@echo "  ENV:             ${ENV}"
	@echo "Full LDFLAGS:"
	@echo "  ${LDFLAGS}"

# Clean the binary
clean:
	@echo "Cleaning..."
	@rm -rf $(DIST_DIR)
	@rm -f $(COVERAGE_FILE)
	@rm -f coverage.html
	@go clean -testcache

QK_GOTOOLCHAIN := $(shell sh scripts/go-toolchain.sh)
# A make assignment beats the environment on purpose: an ambient
# GOTOOLCHAIN must not change what the checks compile with; a
# command-line override still wins.
# Exported too, so scripts/check-stamp.sh keys the stamp on the same toolchain.
export QK_GOTOOLCHAIN
ifneq ($(QK_GOTOOLCHAIN),)
export GOTOOLCHAIN := $(QK_GOTOOLCHAIN)
endif

# check is the gate before every push (scripts/hooks/pre-push): vet, lint,
# known vulnerabilities, gosec, then the tests under the race detector, one
# race suite at a time on the machine (scripts/race-lock.sh). No step is
# skipped: a missing tool fails the target with its install command.
# Lint and gosec fail on findings new since CHECK_BASE; `make audit` lists
# every existing gosec finding.
CHECK_BASE ?= origin/master

check: ## Contrôles obligatoires avant push (vet, lint, govulncheck, gosec, tests -race)
	@echo '==> gofmt'
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	@echo '==> go vet'
	go vet ./...
	@echo '==> golangci-lint'
	@command -v golangci-lint >/dev/null 2>&1 || { echo 'golangci-lint is required: see https://golangci-lint.run/welcome/install/'; exit 1; }
	golangci-lint run --timeout=10m --new-from-merge-base=$(CHECK_BASE)
	@echo '==> govulncheck'
	@command -v govulncheck >/dev/null 2>&1 || { echo 'govulncheck is required: go install golang.org/x/vuln/cmd/govulncheck@latest'; exit 1; }
	govulncheck ./...
	@echo '==> gosec'
	golangci-lint run --timeout=10m --enable-only gosec --new-from-merge-base=$(CHECK_BASE)
	@echo '==> go test -race'
	GOMAXPROCS=4 scripts/race-lock.sh go test -race -p 2 ./...
	@echo '==> check passed'
	@scripts/check-stamp.sh record

audit: ## Liste tous les constats gosec, existants compris
	@command -v gosec >/dev/null 2>&1 || { echo 'gosec is required: go install github.com/securego/gosec/v2/cmd/gosec@latest'; exit 1; }
	gosec -quiet ./...

hooks: ## Installe le crochet pre-push versionné (scripts/hooks)
	git config core.hooksPath scripts/hooks
	chmod +x scripts/hooks/* scripts/race-lock.sh scripts/check-stamp.sh
	@echo 'pre-push hook installed: make check runs before every push'

# NEW: Aide avec tous les targets
help: ## Affiche cette aide
	@echo "$(GREEN)senhub-agent - Commandes disponibles:$(NC)"
	@echo ""
	@echo "$(YELLOW)🔨 Build & Deploy:$(NC)"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | grep -E '(build|package|install|run|watch|clean)' | awk 'BEGIN {FS = ":.*?## "}; {printf "  $(YELLOW)%-15s$(NC) %s\n", $$1, $$2}'
	@echo ""
	@echo "$(YELLOW)🧪 Tests & Qualité:$(NC)"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | grep -E '(test|lint|security|coverage|benchmark)' | awk 'BEGIN {FS = ":.*?## "}; {printf "  $(YELLOW)%-15s$(NC) %s\n", $$1, $$2}'
	@echo ""
	@echo "$(YELLOW)🔄 Workflows:$(NC)"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | grep -E '(pre-commit|quality-check|release)' | awk 'BEGIN {FS = ":.*?## "}; {printf "  $(YELLOW)%-15s$(NC) %s\n", $$1, $$2}'
	@echo ""
	@echo "$(YELLOW)🛠️  Outils:$(NC)"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | grep -E '(install-tools|help)' | awk 'BEGIN {FS = ":.*?## "}; {printf "  $(YELLOW)%-15s$(NC) %s\n", $$1, $$2}'

.PHONY: check hooks audit all build helm-lint build-windows verify-windows-version build-linux build-darwin package package-windows package-windows-msi package-linux packages package-darwin run test test-race benchmark coverage lint lint-fix security install-tools pre-commit quality-check release clean watch create-dist docs-params docs-metrics probesdk-api check-alerts test-oracle test-mysql test-postgresql test-database test-zabbix-import help package-version test-release-manifest check-version-pins set-version test-set-version
