# Repository root Makefile: delegates U1 build/verify targets to
# platform/operator and U15 distribution packaging targets to
# platform/distribution.
.DEFAULT_GOAL := verify

OPERATOR_TARGETS := setup generate manifests verify-manifests test test-integration test-e2e \
	lint security coverage-check test-architecture test-contracts verify build \
	helm-lint license-check fmt vet clean

PACKAGE_TARGETS := package package-sbom package-sign package-bundle package-verify \
	package-test package-test-offline package-lint package-build-dryrun package-refresh \
	package-release-manifest package-license package-hardening package-olm package-gates \
	package-workflow-dryrun package-clean

.PHONY: $(OPERATOR_TARGETS) $(PACKAGE_TARGETS)

$(OPERATOR_TARGETS):
	$(MAKE) -C platform/operator $@

$(PACKAGE_TARGETS):
	$(MAKE) -C platform/distribution $@
