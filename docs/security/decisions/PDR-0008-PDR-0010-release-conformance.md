# Release Conformance Record (PDR-0008 & PDR-0010)

- **Repository:** `namelens/namelens`
- **First Covered Release:** `v0.2.7`
- **Minisign Posture:** Ed25519-only (`docs/security/namelens-minisign.pub`, key
  ID `4A8B478667370E7C`)
- **OpenPGP Primary:** `0CACA49B3119B6BC12B2CA11B9B485F294B9FE07`
  (`docs/security/release-signing-keys.asc`)
- **OpenPGP Signing Subkey:** `DAB70DD758911B26BB45A08C3B75AC591449DEBE`
  (`config/release/signing-subkey.txt`)
- **Designated Anchor Checker:** `decernor` `>= 0.1.9` (CI digest pin in
  `config/release/decernor-ci-sha256.txt`)

## Adopted Controls

### PDR-0008 (Committed Public Identity & Explicit Inputs)

- Public keys (`docs/security/release-signing-keys.asc`,
  `docs/security/namelens-minisign.pub`), fingerprint anchors
  (`keys/expected-fingerprints.txt`, `keys/expected-fingerprints.ndjson`),
  signing subkey (`config/release/signing-subkey.txt`), tagger identity
  (`config/release/tagger-identity.txt`), and asset declaration
  (`config/release/release-assets.json`) are committed in-tree and read as inert
  blobs from the verified tagged commit during release staging.
- `NAMELENS_NAMELENS_RELEASE_TAG` is mandatory with no fallback to `VERSION`;
  generic `RELEASE_TAG` is rejected.
- `NAMELENS_NAMELENS_DECERNOR_BIN` must be an absolute executable regular file
  (`>= 0.1.9`); `PATH` fallback and symlinks are rejected.

### PDR-0010 (Staged Pre-Publish Verification & Read-Only CI)

- `.github/workflows/release.yml` runs strictly with
  `permissions: contents: read`. It verifies the signed annotated tag against
  committed pins and uploads native binaries as GitHub Actions workflow
  artifacts; it never creates or mutates a GitHub Release.
- Maintainer-controlled local ceremony:
  1. Push signed annotated tag `vX.Y.Z` and record ceremony anchor
     (`make release-record-anchor`).
  2. Locate and download verified CI workflow artifacts
     (`make release-find-run`, `make release-download`).
  3. Generate/verify checksums for declared package assets
     (`make release-checksums release-verify-checksums`).
  4. Sign manifests with minisign and OpenPGP (`make release-sign`), stage
     public keys and anchors from the tagged commit
     (`make release-export-keys`), verify keys, signatures, and notes
     (`make release-verify-keys release-verify-signatures release-notes`).
  5. Create draft release (`make release-create-draft`) and upload declared
     provenance (`make release-upload-provenance`) without undrafting.
  6. Reconcile remote draft assets bidirectionally against
     `config/release/release-assets.json`, byte-verify every downloaded draft
     asset against `dist/release/`, re-verify checksums, signatures, and
     anchors, write the external pre-publish verification record
     (`NAMELENS_NAMELENS_PREPUBLISH_RECORD`), and promote the draft to published
     (`make release-publish`).
  7. Run clean-room post-publish verification (`make release-stage-published`).

## Verification Gates

```bash
NAMELENS_NAMELENS_DECERNOR_BIN="$HOME/.local/bin/decernor" make release-provenance-check release-tooling-test
```
