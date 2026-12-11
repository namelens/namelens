# Release Checklist

Standard checklist for NameLens releases to ensure consistency and quality.

## Pre-Release Phase

### Version Planning

- [ ] Feature briefs completed in `.plans/active/<version>/`
- [ ] All planned features implemented and tested
- [ ] Breaking changes documented
- [ ] Version number decided (semantic versioning: MAJOR.MINOR.PATCH)

### Code Quality

- [ ] All tests passing: `make test`
- [ ] Code formatted: `make fmt`
- [ ] Lint checks clean: `make lint`
- [ ] Application builds: `make build`
- [ ] PR-final gate clean: `make pr-final` (strictest local gate; mirrors CI)
- [ ] Manual smoke tests completed:
  - [ ] `./bin/namelens version`
  - [ ] `./bin/namelens check example`
  - [ ] `./bin/namelens serve` (starts without errors)

### Documentation

- [ ] `README.md` reviewed and updated
- [ ] Feature documentation added to `docs/` (if applicable)

### Dependencies

- [ ] `go.mod` dependencies reviewed
- [ ] `go mod tidy` executed
- [ ] No security vulnerabilities in dependencies

## Release Preparation

### Version Updates

- [ ] Update VERSION file: `echo "X.Y.Z" > VERSION`
- [ ] Search for hardcoded version references

### Git Hygiene

- [ ] All changes committed
- [ ] Commit messages follow attribution standard
- [ ] No uncommitted changes: `git status` clean

### Final Validation

- [ ] Fresh clone test: Clone repo fresh, run `make build && make test`
- [ ] CGO builds successfully on current platform

## Release Execution

### Tagging

- [ ] Create GPG-signed annotated git tag using the estate infosec signing
      subkey and pinned tagger identity (`config/release/tagger-identity.txt`):
  ```bash
  GIT_COMMITTER_NAME="3 Leaps Infosec Team" \
  GIT_COMMITTER_EMAIL="infosec@3leaps.net" \
  GNUPGHOME="$NAMELENS_NAMELENS_GPG_HOMEDIR" \
    git tag -s -u "$NAMELENS_NAMELENS_PGP_KEY_ID" vX.Y.Z -m "Release vX.Y.Z"
  ```
- [ ] Push commits: `git push origin main`
- [ ] Push tag: `GOFLAGS="-tags=sysprims_shared" git push origin vX.Y.Z`

### CI Build (Read-Only, Automatic)

When you push a signed annotated tag `vX.Y.Z`, `.github/workflows/release.yml`
runs strictly with `permissions: contents: read`:

1. Verifies the signed annotated tag against committed public pins and anchors
   (`docs/security/`, `keys/`, `config/release/`).
2. Builds CGO-enabled binaries on native runners bound to the verified commit
   and tag object:
   - `ubuntu-latest-x64-s` for `linux-amd64`
   - `ubuntu-latest-arm64-s` for `linux-arm64`
   - `macos-latest` for `darwin-arm64`
3. Uploads the 3 binaries as GitHub Actions workflow artifacts (30-day
   retention). CI **never** creates or publishes a GitHub Release.

### Release Artifacts, Signing & Staged Publication (Maintainer-Only)

Follow the staged pre-publish verification workflow (see
`docs/security/decisions/PDR-0008-PDR-0010-release-conformance.md`):

#### Environment Variables

All env vars use the `NAMELENS_NAMELENS_` prefix (explicit inputs — no fallback
to `VERSION`, and generic `RELEASE_TAG` is rejected):

```bash
# Required explicit tag (include 'v' prefix)
export NAMELENS_NAMELENS_RELEASE_TAG=v<version>

# Designated anchor checker (absolute path, regular executable >= 0.1.9)
export NAMELENS_NAMELENS_DECERNOR_BIN="$HOME/.local/bin/decernor"

# Minisign + PGP signing (both required)
export NAMELENS_NAMELENS_MINISIGN_KEY=/path/to/namelens-release-signing.key
export NAMELENS_NAMELENS_PGP_KEY_ID="DAB70DD758911B26BB45A08C3B75AC591449DEBE!"
export NAMELENS_NAMELENS_GPG_HOMEDIR=/path/to/gnupg

# External ceremony evidence paths
export NAMELENS_NAMELENS_RELEASE_ANCHOR_FILE=/path/to/evidence/v<version>.anchor
export NAMELENS_NAMELENS_PREPUBLISH_RECORD=/path/to/evidence/v<version>.prepublish.json
```

#### Staged Ceremony Sequence

1. Verify tag guard and record ceremony anchor:
   ```bash
   make release-guard-tag-version
   make release-record-anchor
   ```
2. Locate verified CI workflow run and download the 3 native binaries:
   ```bash
   eval "$(make -s release-find-run)"
   make release-clean release-download
   ```
3. Generate and verify checksums for declared package assets, sign manifests,
   stage committed public keys/anchors from the tagged commit, and verify:
   ```bash
   make release-checksums release-verify-checksums
   make release-sign
   make release-export-keys release-verify-keys release-verify-signatures
   make release-notes
   ```
4. Create the draft release and upload declared provenance (stays draft):
   ```bash
   make release-create-draft
   make release-upload-provenance
   ```
5. Byte-verify the remote draft against `dist/release/`, write the pre-publish
   verification record, and promote to published:
   ```bash
   make release-publish
   ```
6. Clean-room post-publish verification:
   ```bash
   make release-stage-published
   ```

## Supported Platforms

NameLens builds with `-tags sysprims_shared` (CGO) for the declared release
targets in `config/release/release-assets.json`:

| OS    | Architecture | Binary Name             | Notes          |
| ----- | ------------ | ----------------------- | -------------- |
| Linux | amd64        | `namelens-linux-amd64`  | Requires glibc |
| Linux | arm64        | `namelens-linux-arm64`  | Requires glibc |
| macOS | arm64        | `namelens-darwin-arm64` | Apple Silicon  |

**Not supported**: Windows, musl/Alpine Linux.

See `docs/operations/builds.md` for build/runtime requirements and recommended
base images.

## Post-Release

### Verification

- [ ] Clean-room post-publish verification passed:
      `make release-stage-published`
- [ ] GitHub Release page shows all 14 declared assets and published state
- [ ] Download and verify at least one binary runs (`namelens version`)

### Communication

- [ ] Announce release (if applicable)
- [ ] Update any downstream references

### Housekeeping

- [ ] Archive old planning docs (move to `.plans/archive/` if needed)
- [ ] Plan next version features

## Troubleshooting

### CGO Build Failures

If builds fail with CGO errors:

1. Ensure `CGO_ENABLED=1` and `-tags sysprims_shared` are set
2. Verify C compiler is available (gcc/clang)

### Version Mismatch

If pre-tag checks fail with version mismatch:

1. Update `VERSION` file: `echo "X.Y.Z" > VERSION`
2. Commit and merge before tagging (never move or delete a published version
   tag)

### Missing Platform Artifacts

If a platform build fails in CI:

1. Check the specific job logs in GitHub Actions
2. Fix the issue on `main` and cut the next patch version (never reuse a
   published tag)

## Quick Reference

All env vars for release signing and staged publication:

| Variable                                | Required | Description                                                           |
| --------------------------------------- | -------- | --------------------------------------------------------------------- |
| `NAMELENS_NAMELENS_RELEASE_TAG`         | Yes      | Explicit canonical release tag (e.g., `v0.2.7`; no VERSION fallback)  |
| `NAMELENS_NAMELENS_DECERNOR_BIN`        | Yes      | Absolute path to `decernor` executable (`>= 0.1.9`, non-symlink)      |
| `NAMELENS_NAMELENS_MINISIGN_KEY`        | Yes      | Path to minisign secret key                                           |
| `NAMELENS_NAMELENS_PGP_KEY_ID`          | Yes      | Exact GPG signing subkey fingerprint with trailing `!`                |
| `NAMELENS_NAMELENS_GPG_HOMEDIR`         | Yes      | Isolated GPG homedir containing signing subkey                        |
| `NAMELENS_NAMELENS_RELEASE_ANCHOR_FILE` | Yes      | External ceremony anchor output path                                  |
| `NAMELENS_NAMELENS_PREPUBLISH_RECORD`   | Yes      | External pre-publish verification record output path                  |
| `NAMELENS_NAMELENS_RELEASE_RUN_ID`      | Download | Verified `release.yml` workflow run ID (from `release-find-run`)      |
| `NAMELENS_NAMELENS_RELEASE_RUN_ATTEMPT` | Download | Verified `release.yml` workflow run attempt (from `release-find-run`) |
