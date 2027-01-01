# Distribution packaging (U15) build/test/release entry points.
# Commands can be run from platform/distribution or via the repository root
# Makefile (make package-*).

SHELL := /bin/bash
GO ?= go
DIST_DIR := $(CURDIR)
REPO_ROOT := $(abspath $(CURDIR)/../..)
export DISTCTL_BIN := $(CURDIR)/bin/distctl

.PHONY: all build package package-sbom package-sign package-bundle package-verify \
	package-test package-test-offline package-lint package-build-dryrun package-refresh \
	package-release-manifest package-license package-hardening package-olm package-gates \
	package-workflow-dryrun package-clean

all: build package-test package-verify

build:
	$(GO) build -trimpath -o bin/distctl ./cmd/distctl

package: build package-test package-verify

package-test: build
	$(GO) test ./... -count=1 -race -covermode=atomic -coverprofile=coverage.out
	@total=$$($(GO) tool cover -func=coverage.out | awk '/^total:/ {gsub("%","",$$3); print $$3}'); \
	awk -v t="$$total" 'BEGIN { if (t < 80) { printf "coverage %.1f%% below 80%% floor\n", t; exit 1 } else { printf "coverage %.1f%% (floor 80%%)\n", t } }'

package-verify: build
	bash scripts/verify-packaging.sh

package-test-offline: build
	bash test/offline.sh

package-lint: build
	bash scripts/lint.sh

package-sbom: build
	bash scripts/sbom.sh --out $(DIST_DIR)/dist/sbom.json \
		$(if $(IMAGE_BUILD_FILE),--image-build "$(IMAGE_BUILD_FILE)") \
		$(if $(SBOM_NOW),--now "$(SBOM_NOW)")

package-sign: build
	@if [ -z "$${SIGN_ARTIFACT:-}" ] || [ -z "$${SIGN_OUT:-}" ]; then \
		echo "package-sign requires SIGN_ARTIFACT=<file> and SIGN_OUT=<sig> (plus signing key env; see docs/release-runbook.md)" >&2; exit 2; \
	fi
	bash scripts/sign.sh artifact --artifact "$$SIGN_ARTIFACT" --name "$${SIGN_NAME:-$$(basename $$SIGN_ARTIFACT)}" --out "$$SIGN_OUT"

package-release-manifest: build
	@if [ -z "$${IMAGE_BUILD_FILE:-}" ] || [ -z "$${SBOM_FILE:-}" ] || [ -z "$${SIGNATURE_FILE:-}" ] || [ -z "$${RELEASE_MANIFEST_OUT:-}" ]; then \
		echo "package-release-manifest requires IMAGE_BUILD_FILE, SBOM_FILE, SIGNATURE_FILE and RELEASE_MANIFEST_OUT" >&2; exit 2; \
	fi
	bash scripts/compose-release-manifest.sh \
		--u1-inputs "$(REPO_ROOT)/config/build/build-inputs.yaml" \
		--image "$$IMAGE_BUILD_FILE" --sbom "$$SBOM_FILE" --signature "$$SIGNATURE_FILE" \
		--out "$$RELEASE_MANIFEST_OUT"

package-bundle: build
	@for v in BUNDLE_VERSION BUNDLE_COMMIT BUNDLE_REPOSITORY BUNDLE_INDEX_DIGEST BUNDLE_SBOM BUNDLE_IMAGE_SIGNATURE BUNDLE_IMAGE_PROVENANCE BUNDLE_IMAGE_ARCHIVES_DIR BUNDLE_VULN_DB_DIR BUNDLE_OUT; do \
		if [ -z "$${!v:-}" ]; then echo "package-bundle requires $$v (see docs/release-runbook.md)" >&2; exit 2; fi; \
	done
	bash scripts/bundle.sh \
		--version "$$BUNDLE_VERSION" --commit "$$BUNDLE_COMMIT" --repository "$$BUNDLE_REPOSITORY" \
		--index-digest "$$BUNDLE_INDEX_DIGEST" \
		--platform "linux/amd64=$${BUNDLE_AMD64_DIGEST:?BUNDLE_AMD64_DIGEST required}" \
		--platform "linux/arm64=$${BUNDLE_ARM64_DIGEST:?BUNDLE_ARM64_DIGEST required}" \
		--sbom "$$BUNDLE_SBOM" --image-signature "$$BUNDLE_IMAGE_SIGNATURE" \
		--image-provenance "$$BUNDLE_IMAGE_PROVENANCE" \
		--images-file "$${BUNDLE_IMAGES_FILE:-$(REPO_ROOT)/config/build/bundle-images.yaml}" \
		--image-archives-dir "$$BUNDLE_IMAGE_ARCHIVES_DIR" \
		--vuln-db-dir "$$BUNDLE_VULN_DB_DIR" --out "$$BUNDLE_OUT"

package-refresh: build
	@if [ -z "$${BUNDLE_DIR:-}" ] || [ -z "$${VULN_DB_MIRROR:-}" ]; then \
		echo "package-refresh requires BUNDLE_DIR, VULN_DB_MIRROR and refresh signing key env" >&2; exit 2; \
	fi
	bash scripts/refresh-bundle.sh --bundle "$$BUNDLE_DIR" --mirror "$$VULN_DB_MIRROR" \
		--schedule "$${REFRESH_SCHEDULE:-security}"

package-license: build
	bash scripts/license-gate.sh

package-hardening: build
	bash scripts/check-hardening.sh

package-olm: build
	bash scripts/olm-validate.sh

package-gates: build
	bash scripts/release-gates.sh $(if $(MODE),--mode $(MODE),)

package-build-dryrun: build
	bash scripts/build-dryrun.sh
	bash test/workflow-dryrun.sh

package-workflow-dryrun: build
	bash test/workflow-dryrun.sh

package-clean:
	rm -rf bin coverage.out dist .verify.* .offline-test.*
