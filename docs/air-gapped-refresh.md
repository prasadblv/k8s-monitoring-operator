# Air-gapped OCI bundle and refresh runbook

The distribution packager (U15) publishes a single offline OCI bundle for
air-gapped installs and for refreshing an installed site. Bundle assembly and
import never fetch from the internet.

## Bundle layout

```
bundle/
  bundle-index.json          # version, commit, digests, artifacts[], vuln-db summary, refresh schedule
  checksums.txt              # sha256sum manifest covering every payload file and bundle-index.json
  bundle-signature.json      # artifact signature over checksums.txt (trust-anchor key)
  provenance.json            # SLSA-style build provenance for the operator image index
  images/                    # digest-pinned images (operator-core, CLI, stack, otel, scanners) + images.json + archives
  charts/                    # Helm chart (operator-core) + index.json
  manifests/                 # CRDs, RBAC, webhook, operator deployment/bootstrap manifests
  olm/                       # CSV, prerequisites, bundle metadata annotations, olm-index.json
  vuln-db/                   # index.json + trivy/ + grype/ scanner databases (fail-closed for U6)
  docs/                      # runbooks, SECURITY.md, release-notes.md
    release/                 # sbom.json, signature.json (image), provenance.json, copies of checksums/signature
```

`checksums.txt` covers every payload file and `bundle-index.json`.
`checksums.txt` itself, `bundle-signature.json`, their `docs/release/` copies,
and an `import-report.json` are excluded (the copies are verified for byte
equality). Signatures are verified only with the pre-pinned
`release-policy/trusted-signers.yaml`; keys shipped inside a bundle are never
trusted.

## Vulnerability database layout (U15 → U6 handoff)

`vuln-db/index.json` has `schemaVersion: 1`, top-level mirror fields
`scanner`, `dbType`, `dbVersion`, `publishedAt`, `files[]` and a `databases[]`
array listing every scanner database (`trivy`, `grype`). Each `files[]` entry
records `path`, `sha256`, `sizeBytes` and `formatVersion`. Per-scanner files
live under `vuln-db/trivy/` and `vuln-db/grype/`.

Freshness policy: security refresh requires databases published within 7 days
(168h); general refresh allows 31 days. Missing, checksum-invalid, unsupported
schema, future-dated, or stale databases fail validation closed.

> **Open contract gap (U15 → U6):** the consumption path for the vulnerability
> database has not been pinned by a shared contract yet. The packaging side
> ships the layout above and the security design (PSD-3) assumes U6 reads it
> from a configurable `SCANNER_DB_DIR` whose default is
> `/var/lib/monitoring-operator/vuln-db`. A Contract Design addendum is
> required before U6/U15 integration; until then U15 treats the layout and
> default path as provisional and fails closed when the DB is absent.

## Offline import (no network)

```bash
# Verify checksums, trust-anchor signature, SBOM/image bindings, OLM and vuln-db,
# then copy into the air-gapped mirror target. --offline is mandatory.
bash platform/distribution/scripts/bundle-import.sh \
  --offline \
  --bundle /media/offline/bundle \
  --target /srv/offline-mirror/bundle
```

Import validates the bundle twice (source and staged copy) and writes
`import-report.json` with `networkFetches: 0`. Run it on an air-gapped host with
outbound network blocked; no outbound connection is attempted. Any missing
file, checksum mismatch, signature failure, tampering, or stale/invalid
`vuln-db` rejects the whole import and leaves the previous target untouched.

## Refresh schedule and ownership

- **Owner:** U15 Release (scheduled CI workflow `.gitea/workflows/scheduled-refresh.yml`
  / `.gitlab-ci.yml` `refresh-security` / `refresh-general`).
- **Security refresh:** weekly (Mondays 02:00 UTC) — pulls mirror DBs, validates
  checksums and freshness (7 days), rebuilds the bundle, re-signs, updates the
  bundle index.
- **General refresh:** monthly (1st of month 03:00 UTC) — same flow with a
  31-day DB freshness threshold.

```bash
bash platform/distribution/scripts/refresh-bundle.sh \
  --bundle <bundle-dir> \
  --mirror <offline-vuln-db-mirror-dir> \
  --schedule security            # or general
# signing key comes from the CI secret store (RELEASE_SIGNING_KEY_FILE)
```

Scheduled CI refresh inputs are bound from repository/CI variables
(`vars.BUNDLE_DIR` and `vars.VULN_DB_MIRROR` on Gitea Actions; project/pipeline
variables `BUNDLE_DIR` and `VULN_DB_MIRROR` on GitLab) through
`scripts/scheduled-refresh.sh`. When a variable is unset or empty the
documented defaults apply:

| Input | Default |
|---|---|
| `BUNDLE_DIR` | `/srv/offline-mirrors/bundle` |
| `VULN_DB_MIRROR` | `/srv/offline-mirrors/vuln-db` |

The signing key is supplied by the CI secret `RELEASE_ARTIFACT_SIGNING_KEY_FILE`
and `RELEASE_SIGNING_KEY_ID` (`release-artifact-2026` in the shipped workflow).
A scheduled run fails closed when the signing secret is unset, the mirror or
bundle directory is missing, or the database is invalid/stale; it never
resolves an empty path. `scripts/scheduled-refresh.sh --print-inputs` prints
the resolved schedule/bundle/mirror for troubleshooting without refreshing.

Refresh properties:

- **Fail-closed:** missing mirror, invalid index schema, checksum mismatch or
  stale DB rejects the refresh; the existing bundle is left byte-for-byte
  unchanged.
- **Atomic:** the new bundle is assembled and validated in a sibling staging
  directory before swapping into place.
- **Idempotent:** when the mirror's database metadata/files are unchanged the
  refresh reports `"result": "unchanged"` and does not rewrite the bundle.

Air-gapped sites periodically import the refreshed bundle using the offline
import command above, or transfer the mirrored OCI artifacts by physical media.

## Troubleshooting

| Symptom | Cause | Action |
|---|---|---|
| `bundle signature: signature verification failed` | wrong key, tampered checksums, or bundle signed by an untrusted key | verify against `release-policy/trusted-signers.yaml`; re-export from the release artifact store |
| `database is stale` | DB `publishedAt` older than the threshold | refresh the offline DB mirror from the internal scanner DB mirror, re-run refresh |
| `missing required scanner "grype"` | mirror index incomplete | restore both trivy and grype entries before refreshing |
| `checksum entry ... missing` / `file ... not covered` | bundle corrupted or extra file added | re-import from the verified release bundle; never patch bundle files by hand |
