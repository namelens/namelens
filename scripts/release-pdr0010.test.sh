#!/usr/bin/env bash
# Positive and negative controls for PDR-0010 read-only CI & staged publication scripts.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$ROOT"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

expect_fail() {
    local desc="$1"
    shift
    if "$@" > /dev/null 2>&1; then
        fail "expected failure: $desc"
    fi
    echo "  [ok] rejected: $desc"
}

echo "=== 1. check-release-workflow-readonly.py ==="
python3 scripts/check-release-workflow-readonly.py .github/workflows/release.yml > /dev/null ||
    fail "repo release.yml failed read-only check"
echo "  [ok] repo release.yml satisfies PDR-0010 read-only posture"

cat > "$work/write-job.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    permissions:
      contents: read
    steps:
      - run: |
          ./scripts/ci-install-decernor.sh
          ./scripts/release-restore-tag-ref.sh
          ./scripts/release-guard-tag-version.sh
          ./scripts/verify-pinned-tag.sh
          ./scripts/release-verify-committed-anchors.sh
  publish:
    needs: verify-signature
    permissions:
      contents: write
    steps:
      - run: echo ok
YAML
expect_fail "job with contents: write" python3 scripts/check-release-workflow-readonly.py "$work/write-job.yml"

cat > "$work/continue-err.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    permissions:
      contents: read
    steps:
      - continue-on-error: true
        run: |
          ./scripts/ci-install-decernor.sh
          ./scripts/release-restore-tag-ref.sh
          ./scripts/release-guard-tag-version.sh
          ./scripts/verify-pinned-tag.sh
          ./scripts/release-verify-committed-anchors.sh
  build:
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - run: echo ok
YAML
expect_fail "verify-signature step with continue-on-error: true" python3 scripts/check-release-workflow-readonly.py "$work/continue-err.yml"

cat > "$work/always-build.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    permissions:
      contents: read
    steps:
      - run: |
          ./scripts/ci-install-decernor.sh
          ./scripts/release-restore-tag-ref.sh
          ./scripts/release-guard-tag-version.sh
          ./scripts/verify-pinned-tag.sh
          ./scripts/release-verify-committed-anchors.sh
  build:
    needs: verify-signature
    if: always()
    permissions:
      contents: read
    steps:
      - run: echo ok
YAML
expect_fail "build job with if: always()" python3 scripts/check-release-workflow-readonly.py "$work/always-build.yml"

cat > "$work/missing-verify-step.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    if: startsWith(github.ref, 'refs/tags/v')
    permissions:
      contents: read
    steps:
      - run: echo skipped
  build:
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - run: echo ok
YAML
expect_fail "verify-signature missing required verification steps" python3 scripts/check-release-workflow-readonly.py "$work/missing-verify-step.yml"

cat > "$work/expr-continue-err.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    if: startsWith(github.ref, 'refs/tags/v')
    permissions:
      contents: read
    steps:
      - continue-on-error: ${{ true }}
        run: |
          ./scripts/ci-install-decernor.sh
          ./scripts/release-restore-tag-ref.sh
          ./scripts/release-guard-tag-version.sh
          ./scripts/verify-pinned-tag.sh
          ./scripts/release-verify-committed-anchors.sh
  build:
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - run: echo ok
YAML
expect_fail "expression continue-on-error: \${{ true }}" python3 scripts/check-release-workflow-readonly.py "$work/expr-continue-err.yml"

cat > "$work/skipped-verify-step.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    if: startsWith(github.ref, 'refs/tags/v')
    permissions:
      contents: read
    steps:
      - if: false
        run: |
          ./scripts/ci-install-decernor.sh
          ./scripts/release-restore-tag-ref.sh
          ./scripts/release-guard-tag-version.sh
          ./scripts/verify-pinned-tag.sh
          ./scripts/release-verify-committed-anchors.sh
  build:
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - run: echo ok
YAML
expect_fail "conditionally skipped verify-signature step" python3 scripts/check-release-workflow-readonly.py "$work/skipped-verify-step.yml"

cat > "$work/commented-verify.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    if: startsWith(github.ref, 'refs/tags/v')
    permissions:
      contents: read
    steps:
      - run: |
          # ./scripts/ci-install-decernor.sh
          # ./scripts/release-restore-tag-ref.sh
          # ./scripts/release-guard-tag-version.sh
          # ./scripts/verify-pinned-tag.sh
          # ./scripts/release-verify-committed-anchors.sh
          echo noop
  build:
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - run: echo ok
YAML
expect_fail "commented-out verification commands" python3 scripts/check-release-workflow-readonly.py "$work/commented-verify.yml"

echo "=== 2. verify-checksums.sh exact declared package coverage ==="
mkdir -p "$work/partial"
echo "a" > "$work/partial/namelens-linux-amd64"
echo "b" > "$work/partial/namelens-linux-arm64"
echo "c" > "$work/partial/namelens-darwin-arm64"
if command -v sha256sum > /dev/null 2>&1; then
    (cd "$work/partial" && sha256sum -- namelens-linux-amd64 namelens-linux-arm64 > SHA256SUMS && sha512sum -- namelens-linux-amd64 namelens-linux-arm64 > SHA512SUMS)
else
    (cd "$work/partial" && shasum -a 256 -- namelens-linux-amd64 namelens-linux-arm64 > SHA256SUMS && shasum -a 512 -- namelens-linux-amd64 namelens-linux-arm64 > SHA512SUMS)
fi
expect_fail "partial manifest missing namelens-darwin-arm64" ./scripts/verify-checksums.sh "$work/partial"

./scripts/generate-checksums.sh "$work/partial" namelens > /dev/null
./scripts/verify-checksums.sh "$work/partial" > /dev/null || fail "complete manifest rejected"
echo "  [ok] verify-checksums enforces exact declared package coverage"

echo "=== 3. release-upload-provenance.sh never undrafts ==="
if grep -qE -- '--draft=false|gh release edit' scripts/release-upload-provenance.sh; then
    fail "release-upload-provenance.sh must not undraft or edit release state"
fi
echo "  [ok] release-upload-provenance.sh leaves release as draft"

echo "=== 4. release-verify-signatures.sh fail-closed negative controls ==="
mkdir -p "$work/incomplete"
if [[ -n "${NAMELENS_NAMELENS_DECERNOR_BIN:-}" ]]; then
    expect_fail "incomplete release directory" ./scripts/release-verify-signatures.sh "$work/incomplete"
fi

echo "=== 5. bash syntax checks on all PDR-0010 scripts ==="
for s in \
    scripts/release-find-run.sh \
    scripts/release-download.sh \
    scripts/release-verify-signatures.sh \
    scripts/release-create-draft.sh \
    scripts/release-upload-provenance.sh \
    scripts/release-publish.sh \
    scripts/release-record-anchor.sh \
    scripts/release-stage-published.sh \
    scripts/verify-checksums.sh \
    scripts/sign-release-manifests.sh; do
    bash -n "$s" || fail "syntax error in $s"
done
echo "  [ok] all 10 PDR-0010 shell scripts pass bash -n"

echo "✅ All PDR-0010 release tooling checks passed"
