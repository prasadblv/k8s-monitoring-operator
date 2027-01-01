# Operator Core (U1) build and verification entry points.
# Commands are run from platform/operator (or via the repository root Makefile).

SHELL := /bin/bash
GO ?= go
CONTROLLER_GEN ?= controller-gen
GOLANGCI_LINT ?= golangci-lint
GOVULNCHECK ?= govulncheck
GOTESTSUM ?= gotestsum
SETUP_ENVTEST ?= setup-envtest
REPO_ROOT := $(abspath $(dir $(lastword $(MAKEFILE_LIST)))/../..)
CRD_DIR := $(REPO_ROOT)/config/crd/bases
RBAC_DIR := $(REPO_ROOT)/config/rbac
WEBHOOK_DIR := $(REPO_ROOT)/config/webhook

.PHONY: all generate manifests verify-manifests test test-integration test-e2e \
	lint security coverage-check test-architecture test-contracts verify \
	build setup setup-envtest fmt vet clean helm-lint license-check

all: verify build

setup: setup-envtest
	@if ! command -v $(CONTROLLER_GEN) >/dev/null 2>&1; then \
		go install sigs.k8s.io/controller-tools/cmd/controller-gen@v0.23.0; \
	fi
	@if ! command -v golangci-lint >/dev/null 2>&1; then \
		echo "golangci-lint not found; install per team toolchain before running 'make lint'"; \
	fi

setup-envtest:
	@if ! command -v $(SETUP_ENVTEST) >/dev/null 2>&1; then \
		go install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest; \
	fi

# Generate deepcopy code (never hand-edited).
generate:
	$(CONTROLLER_GEN) object:headerFile=hack/boilerplate.go.txt paths=./api/...

# Generate CRD manifests from API types (never hand-edited).
manifests:
	$(CONTROLLER_GEN) crd:allowDangerousTypes=true paths=./api/... output:crd:artifacts:config=$(CRD_DIR)
	@echo "Generated CRDs in $(CRD_DIR)"

# Verify generated artifacts are drift-free.
verify-manifests:
	@tmpdir=$$(mktemp -d); \
	trap 'rm -rf "$$tmpdir"' EXIT; \
	$(CONTROLLER_GEN) crd:allowDangerousTypes=true paths=./api/... output:crd:artifacts:config="$$tmpdir"; \
	diff -ru "$(CRD_DIR)" "$$tmpdir" || { echo "CRD manifest drift detected; run 'make manifests'"; exit 1; }; \
	$(CONTROLLER_GEN) object:headerFile=hack/boilerplate.go.txt paths=./api/... output:object:dir="$$tmpdir"; \
	diff -ru api/v1alpha1/zz_generated.deepcopy.go "$$tmpdir/zz_generated.deepcopy.go" || { echo "deepcopy drift detected; run 'make generate'"; exit 1; }; \
	echo "Generated manifests and deepcopy are up to date"

# Unit tests: race-enabled, coverage profile retained.
test:
	$(GO) test ./... -count=1 -race -covermode=atomic -coverprofile=coverage.out

# Integration tests (envtest). Requires setup-envtest assets.
test-integration:
	@assets=$$($(SETUP_ENVTEST) use -p path 2>/dev/null || true); \
	if [ -z "$$assets" ]; then echo "envtest assets unavailable: run 'make setup-envtest'"; exit 1; fi; \
	KUBEBUILDER_ASSETS="$$assets" $(GO) test ./internal/... -tags=integration -count=1 -race -covermode=atomic -coverprofile=coverage-integration.out

# End-to-end tests (kind/k3d). Requires docker + kind + kubectl.
test-e2e:
	bash test/e2e/run.sh

lint:
	@if command -v $(GOLANGCI_LINT) >/dev/null 2>&1; then \
		$(GOLANGCI_LINT) run ./...; \
	else \
		echo "golangci-lint is not installed; refusing to silently skip lint" >&2; exit 1; \
	fi
	$(GO) vet ./...
	@unformatted=$$(gofmt -l cmd api internal test); \
	if [ -n "$$unformatted" ]; then echo "gofmt needed for: $$unformatted"; exit 1; fi

vet:
	$(GO) vet ./...

fmt:
	gofmt -w cmd api internal test

# Security gates: vulnerability scan, secret scan, manifest policy check.
security:
	@if command -v $(GOVULNCHECK) >/dev/null 2>&1; then $(GOVULNCHECK) ./...; else echo "govulncheck not installed" >&2; exit 1; fi
	@bash scripts/secret-scan.sh
	$(GO) test ./internal/manifest/... -count=1

# Coverage floor >= 80% excluding generated code and generated manifests.
coverage-check: test
	@$(GO) run ./hack/coveragecheck -profile coverage.out -min 80

# Architecture import-boundary check (no concrete adapter / cloud SDK in core).
test-architecture:
	$(GO) test ./internal/architecture/... -count=1 -v

# Contract checks: CRD schema vs Contracts 1-4/6, RBAC matrix drift check.
test-contracts:
	$(GO) test ./internal/contracts/... ./internal/rbac/... -count=1 -v

verify: lint test test-architecture test-contracts verify-manifests coverage-check

build:
	$(GO) build -trimpath -o bin/manager ./cmd/manager

helm-lint:
	@if command -v helm >/dev/null 2>&1; then helm lint $(REPO_ROOT)/config/helm/operator-core; else echo "helm not installed; skipping chart lint"; fi

license-check:
	@bash scripts/license-gate.sh

clean:
	rm -rf bin coverage.out coverage-integration.out
