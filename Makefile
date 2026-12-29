#!/usr/bin/make -f

SHELL := /bin/sh
# make install stays explicit: it writes to the live system unless DESTDIR is set.
.DEFAULT_GOAL := check

DESTDIR ?=
prefix ?= /usr

exec_prefix ?= $(prefix)
sbindir ?= $(exec_prefix)/sbin
datadir ?= $(prefix)/share
# bash-completion loads the file that has the name of the command.
completionsdir ?= $(datadir)/bash-completion/completions
sysconfdir ?= /etc
gentoodir ?= $(sysconfdir)/portage
# confdir is where glus reads its settings: Portage's directory on Gentoo, and /etc/glus on Debian and Ubuntu, where
# make install confdir=/etc/glus installs them.
confdir ?= $(gentoodir)

INSTALL ?= install

INSTALL_PROGRAM ?= $(INSTALL)
INSTALL_DATA ?= $(INSTALL) -m 644

GO ?= go
PYTHON ?= python3
BUILD_DIR ?= bin
# Use the portable x86-64 baseline even when the local Go toolchain defaults
# to newer CPU instructions. An explicit GOAMD64 environment/make value wins.
GOAMD64 ?= v1
export GOAMD64
# Embedded release identifier; override with make build VERSION=v1.2.3. Without
# Git it stays empty and the binary falls back to Go module/VCS build metadata.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null)
# Not LDFLAGS: Portage exports linker flags such as -Wl,-O1 under that name.
GO_LDFLAGS = -X github.com/inode64/glus/internal/buildinfo.version=$(VERSION)
TOOLS_VENV := $(CURDIR)/bin/tools-venv
export PATH := $(CURDIR)/bin:$(TOOLS_VENV)/bin:$(CURDIR)/bin/node/node_modules/.bin:$(PATH)

include tools/versions.mk

# The name of the stamp holds the pins and the Go that built the tools, so check installs them again after a change of
# either instead of checking with old ones.
TOOLS_STAMP := bin/.tools-pnpm-$(shell { cat tools/versions.mk; $(GO) env GOVERSION; } | sha256sum | cut -c1-16)

# The gate runs this many steps at once, and one by one with GATE_JOBS=1. The output of a step comes whole.
GATE_JOBS ?= 4
run_steps = @$(MAKE) --no-print-directory --jobs=$(GATE_JOBS) --output-sync=target

.PHONY: install install-mcp-policy uninstall
.PHONY: check check-static check-security tools tools-go tools-bench tools-python tools-node
.PHONY: lint-config modules fmt fmt-check lint nilaway deadcode lint-workflows yaml markdown
.PHONY: publication-check privacy-check vuln retracted vuln-binaries secrets secrets-staged secrets-history
.PHONY: build release test fuzz bench bench-base

# The tests go first because they take the longest.
check: $(TOOLS_STAMP)
	$(run_steps) test check-static check-security build

check-static: lint-config modules fmt-check lint nilaway deadcode lint-production lint-workflows yaml markdown

check-security: publication-check privacy-check vuln retracted vuln-binaries secrets secrets-staged secrets-history

tools: tools-go tools-python tools-node
	@rm -f bin/.tools-*
	@touch $(TOOLS_STAMP)

$(TOOLS_STAMP):
	@$(MAKE) --no-print-directory tools

tools-go: tools-bench
	GOBIN=$(CURDIR)/bin $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)
	GOBIN=$(CURDIR)/bin $(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	GOBIN=$(CURDIR)/bin $(GO) install go.uber.org/nilaway/cmd/nilaway@$(NILAWAY_VERSION)
	GOBIN=$(CURDIR)/bin $(GO) install golang.org/x/tools/cmd/deadcode@$(GOTOOLS_VERSION)
	GOBIN=$(CURDIR)/bin $(GO) install github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)
	GOBIN=$(CURDIR)/bin $(GO) install github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)
	GOBIN=$(CURDIR)/bin $(GO) install github.com/google/yamlfmt/cmd/yamlfmt@$(YAMLFMT_VERSION)

tools-bench:
	GOBIN=$(CURDIR)/bin $(GO) install golang.org/x/perf/cmd/benchstat@$(BENCHSTAT_VERSION)

tools-python:
	$(PYTHON) -m venv "$(TOOLS_VENV)"
	"$(TOOLS_VENV)/bin/python" -m pip install --disable-pip-version-check \
		yamllint==$(YAMLLINT_VERSION)

tools-node:
	mkdir -p "$(CURDIR)/bin/node"
	pnpm --dir "$(CURDIR)/bin/node" add --ignore-scripts --save-exact markdownlint-cli@$(MARKDOWNLINT_VERSION)

lint-config:
	golangci-lint config verify

modules:
	$(GO) mod tidy -diff
	$(GO) mod verify

lint:
	golangci-lint run ./...

# Test calls can hide unused declarations and constant arguments.
.PHONY: lint-production
lint-production:
	golangci-lint run --tests=false --enable-only=unused,unparam ./...

nilaway:
	nilaway -include-pkgs=github.com/inode64/glus -exclude-test-files=false ./...

vuln:
	govulncheck -test ./...

vuln-binaries: build
	govulncheck -mode=binary "$(BUILD_DIR)/glus"

# Fail on any required module version its authors retracted. Retraction data comes from each module's
# latest go.mod, so the lookup runs against a scratch copy and never rewrites go.mod or go.sum.
retracted:
	@set -eu; scratch=$$(mktemp -d); trap 'rm -rf "$$scratch"' 0; \
		cp go.mod "$$scratch"/; if [ -f go.sum ]; then cp go.sum "$$scratch"/; fi; \
		$(GO) list -modfile="$$scratch/go.mod" -mod=mod -m -retracted \
			-f '{{if .Retracted}}{{.Path}} {{.Version}} is retracted: {{join .Retracted "; "}}{{end}}' all \
			> "$$scratch/retracted"; \
		output=$$(sed '/^$$/d' "$$scratch/retracted"); \
		if [ -n "$$output" ]; then printf '%s\n' "$$output" >&2; exit 1; fi

# Public packages count their tests as callers, since other projects import them; the command and its
# internal packages must be reachable from the binary alone.
deadcode:
	@sh tools/check-deadcode.sh "$(GO)"

lint-workflows:
	actionlint

secrets:
	gitleaks dir --redact --no-banner --config .gitleaks.toml .

secrets-staged:
	gitleaks git --pre-commit --staged --redact --no-banner --config .gitleaks.toml .

secrets-history:
	gitleaks git --redact --no-banner --config .gitleaks.toml --log-opts=--all .

# Ignoring a path does not remove an already staged file from a future commit.
publication-check:
	@set -eu; paths=$$(git ls-files -- \
		':(top)hosts' ':(top)reports' ':(top)bin' ':(top)dist' \
		':(top).idea' ':(top).vscode' ':(top).history' ':(top).codex' ':(top).claude/settings.local.json' \
		':(top).env' ':(top).env.*' ':(top,exclude).env.example'); \
		if [ -n "$$paths" ]; then \
			printf '%s\n' 'Private files or generated artifacts are staged or tracked:' "$$paths" >&2; \
			exit 1; \
		fi

# The repository is public: no file may name a host, client or address of the operator's fleet. The scan has to
# know the fleet, so it lives in the operator's private repository next to this checkout, which also installs it as a
# pre-push hook; without it, as in CI, the scan is skipped.
PRIVACY_CHECK ?= ../herramientas-proyectos/comprobar-privacidad.py
privacy-check:
	@if [ -f "$(PRIVACY_CHECK)" ]; then $(PYTHON) "$(PRIVACY_CHECK)" .; \
		else echo "privacy-check: no $(PRIVACY_CHECK); fleet-name scan skipped"; fi

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(GO_LDFLAGS)' -o "$(BUILD_DIR)/glus" ./cmd/glus

# The assets of a release, in $(RELEASE_DIR): a tar.gz and a .deb for each architecture, built for its baseline, and
# their checksums. Building the .deb needs dpkg-deb.
RELEASE_DIR = $(BUILD_DIR)/release
RELEASE_ARCHES ?= amd64 arm64
release:
	@case "$(VERSION)" in \
		''|[!a-zA-Z0-9]*|*[!a-zA-Z0-9._+-]*) \
			echo 'VERSION must start with a letter or digit and hold only letters, digits, dots, _, + or -.' >&2; \
			exit 2 ;; \
		esac
	rm -rf "$(RELEASE_DIR)"
	@set -eu; for arch in $(RELEASE_ARCHES); do \
		build="$(RELEASE_DIR)/build-$$arch"; root="$(RELEASE_DIR)/root-$$arch"; \
		$(MAKE) build GOOS=linux GOARCH="$$arch" GOAMD64=v1 GOARM64=v8.0 VERSION="$(VERSION)" BUILD_DIR="$$build"; \
		$(MAKE) install BUILD_DIR="$$build" DESTDIR="$$root" prefix=/usr sysconfdir=/etc confdir=/etc/glus; \
		packaging/release.sh "$(VERSION)" "$(RELEASE_DIR)" "$$arch"; \
		rm -rf "$$build" "$$root"; \
	done
	cd "$(RELEASE_DIR)" && sha256sum glus* > SHA256SUMS

test:
	mkdir -p "$(BUILD_DIR)"
	$(GO) test -race -shuffle=on -count=1 -timeout=5m -covermode=atomic -coverpkg=./... \
		-coverprofile="$(BUILD_DIR)/coverage.out" ./...
	$(GO) tool cover -func="$(BUILD_DIR)/coverage.out"

# Example: make fuzz FUZZ_PACKAGE=./portage/vdb FUZZ_TARGET=FuzzParseContentsLine
FUZZ_TIME ?= 30s
fuzz:
	@test -n "$(FUZZ_PACKAGE)" -a -n "$(FUZZ_TARGET)" || { echo 'Set FUZZ_PACKAGE and FUZZ_TARGET.'; exit 2; }
	$(GO) test -race -run='^$$' -fuzz='^$(FUZZ_TARGET)$$' -fuzztime=$(FUZZ_TIME) $(FUZZ_PACKAGE)

# The benchmarks only inform for now: make bench runs them into bin/bench.txt and compares that with
# bin/bench-base.txt, if there is one, with benchstat; make bench-base keeps the run as that base. A pattern in BENCH
# limits them, such as make bench BENCH=Read.
BENCH ?= .
BENCH_COUNT ?= 6
bench:
	mkdir -p "$(BUILD_DIR)"
	$(GO) test -run='^$$' -bench='$(BENCH)' -benchmem -count=$(BENCH_COUNT) ./... > "$(BUILD_DIR)/bench.txt"
	@if test -f "$(BUILD_DIR)/bench-base.txt"; then \
		benchstat "$(BUILD_DIR)/bench-base.txt" "$(BUILD_DIR)/bench.txt"; \
	else \
		benchstat "$(BUILD_DIR)/bench.txt"; \
	fi

bench-base: bench
	cp "$(BUILD_DIR)/bench.txt" "$(BUILD_DIR)/bench-base.txt"

fmt:
	golangci-lint fmt ./...

fmt-check:
	@set -eu; output=$$(mktemp); trap 'rm -f "$$output"' 0; \
		golangci-lint fmt --diff ./... > "$$output"; \
		cat "$$output"; test ! -s "$$output"

yaml:
	yamlfmt -lint
	yamllint --strict . .yamlfmt

markdown:
	markdownlint --config .markdownlint.yml '**/*.md' --ignore bin --ignore vendor

# Install what make build wrote. Called glus.sh, the name that schedules and hooks know the maintenance run by,
# glus runs glus update. The settings of the host stay: glus update merges the updates of /etc/portage on its own,
# so a new copy would replace them. A glus.conf counts as the settings: glus reads it while there is no glus.yml,
# and an empty glus.yml would hide it.
install:
	mkdir -p '$(DESTDIR)$(sbindir)' '$(DESTDIR)$(confdir)' '$(DESTDIR)$(datadir)/mcp-programs' \
		'$(DESTDIR)$(completionsdir)'
	$(INSTALL_PROGRAM) '$(BUILD_DIR)/glus' '$(DESTDIR)$(sbindir)'/glus
	ln -sfn glus '$(DESTDIR)$(sbindir)'/glus.sh
	$(INSTALL_DATA) ./conf/mcp-programs/glus.yml '$(DESTDIR)$(datadir)'/mcp-programs/glus.yml
	$(INSTALL_DATA) ./internal/completioncmd/glus.bash '$(DESTDIR)$(completionsdir)'/glus
	test -e '$(DESTDIR)$(confdir)'/glus.yml || test -e '$(DESTDIR)$(confdir)'/glus.conf || \
		$(INSTALL_DATA) ./conf/glus.yml '$(DESTDIR)$(confdir)'/glus.yml
	test -e '$(DESTDIR)$(confdir)'/lostfiles.yml || \
		$(INSTALL_DATA) ./conf/lostfiles.yml '$(DESTDIR)$(confdir)'/lostfiles.yml

# MCP authorization is opt-in and an existing administrator policy must survive upgrades.
install-mcp-policy:
	mkdir -p '$(DESTDIR)$(confdir)'
	test -e '$(DESTDIR)$(confdir)'/glus-mcp.json || \
		$(INSTALL_DATA) ./conf/glus-mcp.json '$(DESTDIR)$(confdir)'/glus-mcp.json

uninstall:
	rm -f '$(DESTDIR)$(sbindir)'/glus '$(DESTDIR)$(sbindir)'/glus.sh
	rm -f '$(DESTDIR)$(datadir)'/mcp-programs/glus.yml
	rm -f '$(DESTDIR)$(completionsdir)'/glus
	rm -f '$(DESTDIR)$(confdir)'/glus.yml
	rm -f '$(DESTDIR)$(confdir)'/lostfiles.yml
