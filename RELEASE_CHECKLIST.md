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

- [ ] Create annotated git tag: `git tag -a vX.Y.Z -m "Release vX.Y.Z"`
- [ ] Push commits: `git push origin main`
- [ ] Push tag: `git push origin vX.Y.Z`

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

#### Signing Workflow

- [ ] Verify VERSION matches release tag:

  ```bash
  make release-guard-tag-version NAMELENS_NAMELENS_RELEASE_TAG=v<version>
  ```

- [ ] Download CI-built artifacts:

  ```bash
  make release-clean
  make release-download
  ```

- [ ] Generate checksum manifests:

  ```bash
  make release-checksums
  make release-verify-checksums
  ```

- [ ] Sign manifests (minisign required; PGP optional):

  ```bash
  make release-sign
  ```

- [ ] Export public keys into `dist/release/`: `make release-export-keys`
- [ ] Verify exported keys are public-only: `make release-verify-keys`
- [ ] Copy release notes into `dist/release/`: `make release-notes`
- [ ] Upload provenance assets and publish release: `make release-upload`
  - This uploads manifests + signatures + public keys + notes
  - Automatically publishes the release (removes draft status)
  - If you are doing a fully manual release build (no CI artifacts), use:
    `make release-upload-all`

## Supported Platforms

NameLens uses `go-libsql` which requires CGO and only supports:

| OS    | Architecture | Binary Name                 | Notes                   |
| ----- | ------------ | --------------------------- | ----------------------- |
| Linux | amd64        | `namelens-linux-amd64`      | Requires glibc          |
| Linux | arm64        | `namelens-linux-arm64`      | Requires glibc          |
| macOS | amd64        | `namelens-darwin-amd64`     | Intel Macs              |
| macOS | arm64        | `namelens-darwin-arm64`     | Apple Silicon           |
| macOS | universal    | `namelens-darwin-universal` | Fat binary (Intel + AS) |

**Not supported**: Windows, musl/Alpine Linux.

See `docs/operations/builds.md` for build/runtime requirements and recommended
base images.

## Post-Release

### Verification

- [ ] GitHub Release page shows all expected artifacts
- [ ] Download and verify at least one binary works
- [ ] Verify checksums: `sha256sum -c SHA256SUMS --ignore-missing`
- [ ] Verify signature: `minisign -Vm SHA256SUMS -p namelens-minisign.pub`

### Communication

- [ ] Announce release (if applicable)
- [ ] Update any downstream references

### Housekeeping

- [ ] Archive old planning docs (move to `.plans/archive/` if needed)
- [ ] Plan next version features

## Troubleshooting

### CGO Build Failures

If builds fail with CGO errors:

1. Ensure `CGO_ENABLED=1` is set
2. Verify C compiler is available (gcc/clang)
3. Check go-libsql version compatibility

### Version Mismatch

If release fails with version mismatch:

1. Update VERSION file: `echo "X.Y.Z" > VERSION`
2. Commit and push
3. Delete the tag: `git tag -d vX.Y.Z && git push origin :refs/tags/vX.Y.Z`
4. Re-tag and push

### Missing Platform Artifacts

If a platform build fails:

1. Check the specific job logs in GitHub Actions
2. The workflow uses `fail-fast: false` so other platforms continue
3. Fix the issue and re-run the failed job, or delete tag and re-release

## Signing Key Setup

### Minisign (Required)

```bash
# Generate key pair (one-time)
minisign -G -p namelens.pub -s namelens.key

# Store securely and set env vars in your shell profile
export NAMELENS_NAMELENS_MINISIGN_KEY=/secure/path/namelens.key
export NAMELENS_NAMELENS_MINISIGN_PUB=/secure/path/namelens.pub
```

### PGP (Optional)

```bash
# Use isolated GPG homedir for signing keys
export NAMELENS_NAMELENS_GPG_HOMEDIR=/secure/path/gnupg-3leaps
export NAMELENS_NAMELENS_PGP_KEY_ID="security@3leaps.net"
```

### Quick Reference

All env vars for release signing:

| Variable                         | Required | Description                                               |
| -------------------------------- | -------- | --------------------------------------------------------- |
| `NAMELENS_NAMELENS_RELEASE_TAG`  | Yes      | Release tag (e.g., `v0.1.0`)                              |
| `NAMELENS_NAMELENS_MINISIGN_KEY` | Yes      | Path to minisign secret key                               |
| `NAMELENS_NAMELENS_MINISIGN_PUB` | No       | Path to minisign public key (derived from key if not set) |
| `NAMELENS_NAMELENS_PGP_KEY_ID`   | No       | GPG key ID for PGP signing                                |
| `NAMELENS_NAMELENS_GPG_HOMEDIR`  | If PGP   | GPG homedir containing signing key                        |
