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

expect_fail_msg() {
    local desc="$1"
    local expected_substr="$2"
    shift 2
    local out
    if out="$("$@" 2>&1)"; then
        fail "expected failure: $desc"
    fi
    if ! grep -Fq -- "$expected_substr" <<< "$out"; then
        fail "unexpected diagnostic for '$desc' (wanted '$expected_substr', got: $out)"
    fi
    echo "  [ok] rejected ($expected_substr): $desc"
}

echo "=== 1. check-release-workflow-readonly.py ==="
python3 scripts/check-release-workflow-readonly.py .github/workflows/release.yml > /dev/null ||
    fail "repo release.yml failed read-only check"
echo "  [ok] repo release.yml satisfies PDR-0010 read-only posture"

# Construct an isolated valid base workflow and verify it passes BEFORE mutating individual defects.
cat > "$work/valid-base.yml" << 'YAML'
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
          set -euo pipefail
          NAMELENS_NAMELENS_DECERNOR_BIN="$(./scripts/ci-install-decernor.sh "$tool_dir")"
          ./scripts/release-restore-tag-ref.sh
          NAMELENS_NAMELENS_REQUIRE_TAG=1 ./scripts/release-guard-tag-version.sh
          ./scripts/verify-pinned-tag.sh
          ./scripts/release-verify-committed-anchors.sh
  build:
    if: startsWith(github.ref, 'refs/tags/v')
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - run: echo ok
YAML
python3 scripts/check-release-workflow-readonly.py "$work/valid-base.yml" > /dev/null ||
    fail "valid base workflow fixture unexpectedly failed"

mutate_base() {
    local old="$1" new="$2" out="$3"
    python3 - "$work/valid-base.yml" "$old" "$new" "$out" << 'PY'
import pathlib, sys
src, old, new, out = sys.argv[1:5]
text = pathlib.Path(src).read_text(encoding="utf-8")
assert old in text, f"pattern not found: {old!r}"
pathlib.Path(out).write_text(text.replace(old, new, 1), encoding="utf-8")
PY
}

mutate_base "contents: read" "contents: write" "$work/write-wf.yml"
expect_fail_msg "contents: write" "permissions must be exactly" python3 scripts/check-release-workflow-readonly.py "$work/write-wf.yml"

mutate_base "      - run: |" $'      - continue-on-error: ${{ true }}\n        run: |' "$work/expr-continue.yml"
expect_fail_msg "expression continue-on-error" "continue-on-error must be absent or literal false" python3 scripts/check-release-workflow-readonly.py "$work/expr-continue.yml"

mutate_base "      - run: |" $'      - if: false\n        run: |' "$work/skip-step.yml"
expect_fail_msg "conditionally skipped verify step" "conditional step skipping is forbidden" python3 scripts/check-release-workflow-readonly.py "$work/skip-step.yml"

mutate_base "./scripts/verify-pinned-tag.sh" "echo ./scripts/verify-pinned-tag.sh" "$work/echo-verify.yml"
expect_fail_msg "inert echoed verify marker" "missing exact verification command" python3 scripts/check-release-workflow-readonly.py "$work/echo-verify.yml"

mutate_base "./scripts/verify-pinned-tag.sh" $'exit 0\n          ./scripts/verify-pinned-tag.sh' "$work/unreachable-verify.yml"
expect_fail_msg "unreachable verify after exit 0" "forbidden bypass/exit construct" python3 scripts/check-release-workflow-readonly.py "$work/unreachable-verify.yml"

mutate_base "./scripts/verify-pinned-tag.sh" "./scripts/verify-pinned-tag.sh || true" "$work/ignored-failure.yml"
expect_fail_msg "ignored verify failure with || true" "forbidden bypass/exit construct" python3 scripts/check-release-workflow-readonly.py "$work/ignored-failure.yml"

mutate_base "./scripts/verify-pinned-tag.sh" "# ./scripts/verify-pinned-tag.sh" "$work/commented-verify.yml"
expect_fail_msg "commented-out verify command" "missing exact verification command" python3 scripts/check-release-workflow-readonly.py "$work/commented-verify.yml"

mutate_base $'  build:\n    if: startsWith(github.ref, \'refs/tags/v\')' $'  build:\n    if: "!success()"' "$work/negated-success.yml"
expect_fail_msg "build job with !success() condition" "if condition must be" python3 scripts/check-release-workflow-readonly.py "$work/negated-success.yml"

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
expect_fail_msg "partial manifest missing namelens-darwin-arm64" "package coverage mismatch" ./scripts/verify-checksums.sh "$work/partial"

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
    expect_fail_msg "incomplete release directory" "required verification file missing" ./scripts/release-verify-signatures.sh "$work/incomplete"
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
