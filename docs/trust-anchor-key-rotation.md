# Trust anchor and signing key rotation runbook

## Trust root

Verification trusts only `release-policy/trusted-signers.yaml`, committed by a
separately reviewed pull request:

- `signers.artifact-signing`: keys allowed to sign image signatures, SBOMs,
  checksums and bundles.
- `signers.tag-signing`: keys allowed to sign annotated semver release tags.
- Every key record carries `keyId`, `algorithm: ed25519`, base64 raw
  `publicKey`, `fingerprint` (sha256 of the raw public key), `status`
  (`active` | `rotating` | `revoked`), optional `validFrom`/`validUntil` and
  `roles`.
- Verification rejects: unknown key IDs, revoked keys, keys outside their
  validity window, keys listed under the wrong role (an artifact key cannot
  sign a tag and vice versa), and any key material supplied inside a bundle or
  signature file. A bundle never carries the sole verification key.
- `rotationPolicy.dualApproval` must be true; the trust anchor validator fails
  otherwise.

Private keys never enter git. They live in the CI secret store, KMS/Vault, or
an offline key store with access restricted to the release job.

## Rotation procedure (dual approval)

1. Generate the new ed25519 key pair in the key store. Export only the public
   key and fingerprint.
2. Open a PR adding the new key under the appropriate role with `status:
   active` (or `rotating` during overlap) and `validFrom`. The PR requires
   approvals from the Security Lead and a second release owner (dual approval).
3. Record the rotation: sign a rotation statement with the **previously trusted
   key** (for example tag the rotation PR commit with the old tag-signing key,
   or attach a signed rotation record using the old artifact key). This proves
   continuity from the old trust root.
4. Overlap: both old and new keys may be listed with `status: active`/
   `rotating` until the overlap window (`rotationPolicy.overlapDays`, default
   30 days) ends, so artifacts signed by either verify.
5. Update CI secret references to the new key ID. Verify a dry-run signature
   with the new key against the updated trust anchor before cutting a release.
6. After the overlap window, set the old key `status: revoked` in a second
   dual-approved PR. Never delete a key record; keep it revoked for audit
   history.

## Emergency revocation

If a signing key is suspected compromised:

1. Emergency dual-approved PR sets the key `status: revoked` immediately.
2. Re-sign affected release artifacts (SBOM, signatures, bundle) with a
   replacement key in the same or a follow-up PR; publish a security advisory.
3. Rotate any release artifacts previously signed only with the revoked key and
   re-publish the offline bundle. Tags signed with a revoked key require a new
   patch release signed with the new tag key; existing tags are never moved or
   rewritten.

## Verification commands

```bash
# Validate the trust anchor structure and fingerprints
platform/distribution/bin/distctl verify signature \
  --signature dist/checksums.txt.sig.json \
  --trust-anchor release-policy/trusted-signers.yaml \
  --artifact dist/checksums.txt

# Tags must be verified with the tag-signing key only
bash platform/distribution/scripts/tag-verify.sh \
  --repo . --tag v0.1.0-alpha.1 \
  --trust-anchor release-policy/trusted-signers.yaml
```
