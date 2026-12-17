.PHONY: help plugin-powerdns plugin-powerdns-smoke install test build run clean docker-build docker-run build-offline release go-check gopls-logs lint-backend lint-agent lint-plugins lint-fast lint-staticcheck-only lint-markdown security-local

# Default target
help:
	@echo "Charon Build System"
	@echo ""
	@echo "Available targets:"
	@echo "  install                - Install all dependencies (backend + frontend)"
	@echo "  test                   - Run all tests (backend + frontend)"
	@echo "  build                  - Build backend and frontend"
	@echo "  run                    - Run backend in development mode"
	@echo "  clean                  - Clean build artifacts"
	@echo "  docker-build           - Build Docker image"
	@echo "  docker-build-versioned - Build Docker image stamped with the local build version"
	@echo "  docker-run             - Run Docker container"
	@echo "  docker-dev             - Run Docker in development mode"
	@echo "  release                - Create a new semantic version release (interactive)"
	@echo "  dev                    - Run both backend and frontend in dev mode (requires tmux)"
	@echo "  go-check               - Verify backend build readiness (runs scripts/check_go_build.sh)"
	@echo "  gopls-logs             - Collect gopls diagnostics (runs scripts/gopls_collect.sh)"
	@echo "  local-patch-report     - Generate local patch coverage report"
	@echo "  plugin-powerdns        - Build and test the PowerDNS plugin"
	@echo "  plugin-powerdns-smoke  - plugin.Open smoke test against a fresh PowerDNS plugin build"
	@echo "  lint-plugins           - golangci-lint (full config) on the PowerDNS plugin"
	@echo ""
	@echo "Security targets:"
	@echo "  security-scan          - Quick security scan (govulncheck on Go deps)"
	@echo "  security-local         - Run govulncheck + semgrep (p/golang) locally before push"
	@echo "  security-scan-full     - Full container scan with Trivy"
	@echo "  security-scan-deps     - Check for outdated Go dependencies"

# Install all dependencies
install:
	@echo "Installing backend dependencies..."
	cd backend && go mod download
	@echo "Installing frontend dependencies..."
	cd frontend && npm install --ignore-scripts

# Install Go development tools
install-tools:
	@echo "Installing Go development tools..."
	go install gotest.tools/gotestsum@latest
	@echo "Tools installed successfully"

# Install go 1.26.0 system-wide and setup GOPATH/bin
install-go:
	@echo "Installing go 1.26.0 and gopls (requires sudo)"
	sudo ./scripts/install-go-1.26.0.sh

# Clear Go and gopls caches
clear-go-cache:
	@echo "Clearing Go and gopls caches"
	./scripts/clear-go-cache.sh

# Run all tests
test:
	@echo "Running backend tests..."
	cd backend && go test -v ./...
	@echo "Running frontend lint..."
	cd frontend && npm run lint

# Build backend and frontend
build:
	@echo "Building frontend..."
	cd frontend && npm run build
	@echo "Building backend..."
	cd backend && go build -o bin/api ./cmd/api

# Local builds use the resolver's "local" channel (X.Y.Z+local.<sha7>[.dirty]).
# The frontend build does not read a version, so only the backend is stamped.
build-versioned:
	@echo "Building frontend..."
	cd frontend && npm run build
	@echo "Building backend (versioned)..."
	cd backend && \
	VERSION=$$(bash $(CURDIR)/scripts/ci/resolve-build-version.sh --channel local) || exit 1; \
	GIT_COMMIT=$$(git rev-parse --short HEAD); \
	BUILD_DATE=$$(date -u +'%Y-%m-%dT%H:%M:%SZ'); \
	go build -ldflags "-X github.com/styxworks/charon/backend/internal/version.Version=$$VERSION -X github.com/styxworks/charon/backend/internal/version.GitCommit=$$GIT_COMMIT -X github.com/styxworks/charon/backend/internal/version.BuildTime=$$BUILD_DATE" -o bin/api ./cmd/api

# Run backend in development mode
run:
	cd backend && go run ./cmd/api

# Run frontend in development mode
run-frontend:
	cd frontend && npm run dev

# Clean build artifacts
clean:
	@echo "Cleaning build artifacts..."
	rm -rf backend/bin backend/data
	rm -rf frontend/dist frontend/node_modules
	go clean -cache

# Build Docker image
docker-build:
	docker compose -f .docker/compose/docker-compose.yml build

# Build Docker image with version
docker-build-versioned:
	@VERSION=$$(bash $(CURDIR)/scripts/ci/resolve-build-version.sh --channel local) || exit 1; \
	IMAGE_TAG=$$(printf '%s' "$$VERSION" | tr '+' '-'); \
	BUILD_DATE=$$(date -u +'%Y-%m-%dT%H:%M:%SZ'); \
	VCS_REF=$$(git rev-parse HEAD 2>/dev/null || echo "unknown"); \
	docker build \
		--build-arg VERSION=$$VERSION \
		--build-arg BUILD_DATE=$$BUILD_DATE \
		--build-arg VCS_REF=$$VCS_REF \
		-t charon:$$IMAGE_TAG \
		-t charon:latest \
		.

# Build the image WITHOUT pulling the prebuilt toolchain image — compiles the
# custom Caddy + CrowdSec binaries from source (caddy-inline / crowdsec-inline).
# Use offline / air-gapped, or when not logged in to GHCR. Slow (~14 min extra).
#
# The two --build-arg selectors below are the single source of truth for "build
# the inline path". Overridable knobs (used by .github/workflows/build-offline.yml):
#   DOCKER_BUILD        - builder command (default "docker build"; CI passes
#                         "docker buildx build" for GHA layer caching)
#   BUILD_OFFLINE_ARGS  - extra flags (e.g. --platform, --load, --cache-from/to)
DOCKER_BUILD ?= docker build
BUILD_OFFLINE_ARGS ?=
build-offline:
	$(DOCKER_BUILD) \
		--build-arg CADDY_BUILDER_SRC=caddy-inline \
		--build-arg CROWDSEC_BUILDER_SRC=crowdsec-inline \
		$(BUILD_OFFLINE_ARGS) \
		-t charon:offline \
		.

# Run Docker containers (production)
docker-run:
	docker compose -f .docker/compose/docker-compose.yml up -d

# Run Docker containers (development)
docker-dev:
	docker compose -f .docker/compose/docker-compose.yml -f .docker/compose/docker-compose.dev.yml up

# Stop Docker containers
docker-stop:
	docker compose -f .docker/compose/docker-compose.yml down

# View Docker logs
docker-logs:
	docker compose -f .docker/compose/docker-compose.yml logs -f

# Development mode (requires tmux)
dev:
	@command -v tmux >/dev/null 2>&1 || { echo "tmux is required for dev mode"; exit 1; }
	tmux new-session -d -s charon 'cd backend && go run ./cmd/api'
	tmux split-window -h -t charon 'cd frontend && npm run dev'
	tmux attach -t charon

# Create a new release (interactive script)
release:
	@./scripts/release.sh

go-check:
	./scripts/check_go_build.sh

gopls-logs:
	./scripts/gopls_collect.sh

local-patch-report:
	bash scripts/local-patch-report.sh

# Security scanning targets
security-scan:
	@echo "Running security scan (govulncheck)..."
	@./scripts/security-scan.sh

security-local: ## Run govulncheck + semgrep (p/golang) before push — fast local gate
	@echo "[1/2] Running govulncheck..."
	@./scripts/security-scan.sh
	@echo "[2/2] Running Semgrep (p/golang, ERROR+WARNING)..."
	@SEMGREP_CONFIG=p/golang ./scripts/pre-commit-hooks/semgrep-scan.sh

security-scan-full:
	@echo "Building local Docker image for security scan..."
	docker build --build-arg VCS_REF=$(shell git rev-parse HEAD) -t charon:local .
	@echo "Running Trivy container scan..."
	docker run --rm \
		-v /var/run/docker.sock:/var/run/docker.sock \
		-v $(HOME)/.cache/trivy:/root/.cache/trivy \
		aquasec/trivy:latest image \
		--severity CRITICAL,HIGH \
		charon:local

security-scan-deps:
	@echo "Scanning Go dependencies..."
	cd backend && go list -m -json all | docker run --rm -i aquasec/trivy:latest sbom --format json - 2>/dev/null || true
	@echo "Checking for Go module updates..."
	cd backend && go list -m -u all | grep -E '\[.*\]' || echo "All modules up to date"

# Quality Assurance targets
# Full golangci-lint config (backend/.golangci.yml) is shared by backend and agent.
# The version pin below is tracked by Renovate and must match .github/workflows/quality-checks.yml.
# A cold cache needs far longer than the CI default; override with GOLANGCI_TIMEOUT=... if needed.
GOLANGCI_TIMEOUT ?= 25m

lint-backend:
	@echo "Running golangci-lint (full config) on backend..."
	@# renovate: datasource=github-releases depName=golangci/golangci-lint
	docker run --rm -v $(PWD):/app -w /app/backend golangci/golangci-lint:v2.16.0 golangci-lint run -v --timeout=$(GOLANGCI_TIMEOUT) ./...

lint-agent:
	@echo "Running golangci-lint (full config, shared from backend/) on agent..."
	@# renovate: datasource=github-releases depName=golangci/golangci-lint
	docker run --rm -v $(PWD):/app -w /app/agent golangci/golangci-lint:v2.16.0 golangci-lint run -v --timeout=$(GOLANGCI_TIMEOUT) --config ../backend/.golangci.yml ./...

lint-plugins:
	@echo "Running golangci-lint (full config, shared from backend/) on plugins/powerdns..."
	@# renovate: datasource=github-releases depName=golangci/golangci-lint
	docker run --rm -v $(PWD):/app -w /app/plugins/powerdns golangci/golangci-lint:v2.16.0 golangci-lint run -v --timeout=$(GOLANGCI_TIMEOUT) --config ../../backend/.golangci.yml ./...

lint-fast:
	@echo "Running fast linters (staticcheck, govet, errcheck, ineffassign, unused) — backend + agent..."
	cd backend && golangci-lint run --config ../.golangci-fast.yml ./...
	cd agent && golangci-lint run --config ../.golangci-fast.yml ./...

lint-staticcheck-only:
	@echo "Running staticcheck only — backend + agent..."
	cd backend && golangci-lint run --config ../.golangci-fast.yml --enable-only staticcheck ./...
	cd agent && golangci-lint run --config ../.golangci-fast.yml --enable-only staticcheck ./...

lint-markdown:
	@echo "Running markdownlint on all tracked markdown files..."
	scripts/pre-commit-hooks/markdownlint-staged.sh

lint-docker:
	@echo "Running Hadolint..."
	docker run --rm -i hadolint/hadolint < Dockerfile

test-race:
	@echo "Running Go tests with race detection..."
	cd backend && go test -race -v ./...

check-module-coverage:
	@echo "Running module-specific coverage checks (backend + agent)"
	@bash scripts/check-module-coverage.sh

benchmark:
	@echo "Running Go benchmarks..."
	cd backend && go test -bench=. -benchmem ./...

integration-test:
	@echo "Running integration tests..."
	@./scripts/integration-test.sh

# Build the bundled PowerDNS plugin and run its tests.
# The plugin MUST be built with the same toolchain, flags and dependency
# versions as the host binary (no -trimpath, -race or -cover), otherwise
# plugin.Open rejects it. The workspace (go.work) pins the shared dependencies.
plugin-powerdns:
	@echo "Building and testing the PowerDNS plugin..."
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	cd plugins/powerdns && \
	CGO_ENABLED=1 go build -buildmode=plugin -o "$$tmp/powerdns.so" . && \
	CGO_ENABLED=1 go test -count=1 ./...

# Prove a freshly rebuilt powerdns.so loads into the host (plugin.Open).
# Always rebuilds into a temp dir; never reuses plugins/powerdns/powerdns.so.
plugin-powerdns-smoke:
	@echo "Smoke-testing plugin.Open against a freshly built PowerDNS plugin..."
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	(cd plugins/powerdns && CGO_ENABLED=1 go build -buildmode=plugin -o "$$tmp/powerdns.so" .) && \
	cd backend && CGO_ENABLED=1 CHARON_SMOKE_PLUGIN_SO="$$tmp/powerdns.so" \
	go test -tags plugin_smoke -run TestPluginSmoke ./internal/services -count=1
