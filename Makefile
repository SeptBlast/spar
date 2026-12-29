.PHONY: test lint lint-all spell envtest-assets test-envtest test-e2e perf web dev build notices release-dry

test:
	go test ./internal/...

lint:
	golangci-lint run ./...

# Every finding, including the stricter linters' backlog in existing code.
lint-all:
	golangci-lint run --new-from-merge-base= ./...

# Typos; config in .codespellrc.
spell:
	uvx codespell

ENVTEST_PKG := sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.2
ENVTEST_K8S := 1.37.x

envtest-assets:
	@go run $(ENVTEST_PKG) use $(ENVTEST_K8S) -p path

# ENVTEST_FLAGS adds go test flags; CI sets coverage of ./internal/... for Sonar.
test-envtest:
	KUBEBUILDER_ASSETS="$$(go run $(ENVTEST_PKG) use $(ENVTEST_K8S) -p path)" go test -tags envtest -count=1 -timeout 10m $(ENVTEST_FLAGS) ./test/envtest/...

# Needs a kind cluster: kind create cluster --config test/e2e/kind.yaml
test-e2e:
	go test -tags e2e -count=1 -timeout 10m -v ./test/e2e/...

perf:
	KUBEBUILDER_ASSETS="$$(go run $(ENVTEST_PKG) use $(ENVTEST_K8S) -p path)" go test -tags "envtest perf" -count=1 -timeout 20m -run Perf -v ./test/envtest/...

web:
	npm --prefix web ci && npm --prefix web run build

# The Wails CLI (v2.17.0) is installed with `go install`; fall back to
# $(go env GOPATH)/bin when it is not on PATH.
WAILS ?= $(or $(shell command -v wails 2>/dev/null),$(shell go env GOPATH)/bin/wails)

# WAILS_DEV_FLAGS passes extra flags, e.g. -tags webkit2_41 on Linux.
dev:
	cd cmd/spar && $(WAILS) dev $(WAILS_DEV_FLAGS)

build:
	cd cmd/spar && $(WAILS) build

# THIRD_PARTY_NOTICES.txt for the Go modules and npm packages Spar ships.
notices:
	scripts/third-party-notices.sh

# Unsigned universal build and DMG in dist/, as the release workflow does it
# (VERSION=0.1.0 make release-dry). Signing and notarizing run only in CI.
release-dry:
	VERSION=$${VERSION:-0.0.0-dev} scripts/release/macos.sh
