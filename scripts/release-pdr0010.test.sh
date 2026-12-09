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

# Use an isolated copy of the real workflow (verified valid first) and mutate single defects.
cp .github/workflows/release.yml "$work/valid-base.yml"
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

mutate_base $'\npermissions:\n  contents: read' $'\npermissions:\n  contents: write' "$work/write-wf.yml"
expect_fail_msg "extra write permission" "permissions must be exactly" python3 scripts/check-release-workflow-readonly.py "$work/write-wf.yml"

mutate_base "shell: bash" "shell: sh" "$work/bad-shell.yml"
expect_fail_msg "non-bash workflow shell" "defaults.run.shell must be 'bash'" python3 scripts/check-release-workflow-readonly.py "$work/bad-shell.yml"

mutate_base "        id: verify" $'        id: verify\n        shell: sh' "$work/step-shell.yml"
expect_fail_msg "verify-signature step shell override" "step-level shell override is forbidden" python3 scripts/check-release-workflow-readonly.py "$work/step-shell.yml"

mutate_base "        id: verify" $'        id: verify\n        continue-on-error: ${{ true }}' "$work/expr-continue.yml"
expect_fail_msg "expression continue-on-error" "continue-on-error must be absent or literal false" python3 scripts/check-release-workflow-readonly.py "$work/expr-continue.yml"

mutate_base "        id: verify" $'        id: verify\n        if: false' "$work/skip-step.yml"
expect_fail_msg "conditionally skipped verify step" "conditional step skipping is forbidden" python3 scripts/check-release-workflow-readonly.py "$work/skip-step.yml"

mutate_base "./scripts/verify-pinned-tag.sh" "if false; then ./scripts/verify-pinned-tag.sh; fi" "$work/false-cond.yml"
expect_fail_msg "verify inside false conditional" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/false-cond.yml"

mutate_base "./scripts/verify-pinned-tag.sh" $'uncalled() {\n            ./scripts/verify-pinned-tag.sh\n          }' "$work/uncalled-fn.yml"
expect_fail_msg "verify inside uncalled function" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/uncalled-fn.yml"

mutate_base "./scripts/verify-pinned-tag.sh" $'cat <<\'EOF\' >/dev/null\n          ./scripts/verify-pinned-tag.sh\n          EOF' "$work/heredoc-verify.yml"
expect_fail_msg "verify inside heredoc" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/heredoc-verify.yml"

mutate_base "./scripts/verify-pinned-tag.sh" $'exit 0;\n          ./scripts/verify-pinned-tag.sh' "$work/exit0-punct.yml"
expect_fail_msg "unreachable verify after exit 0;" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/exit0-punct.yml"

mutate_base "./scripts/verify-pinned-tag.sh" $'set +o errexit\n          ./scripts/verify-pinned-tag.sh' "$work/errexit-off.yml"
expect_fail_msg "set +o errexit before verify" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/errexit-off.yml"

mutate_base $'  build-linux:\n    if: startsWith(github.ref, \'refs/tags/v\')' $'  build-linux:\n    if: "!success()"' "$work/negated-success.yml"
expect_fail_msg "build job with !success() condition" "if condition must be" python3 scripts/check-release-workflow-readonly.py "$work/negated-success.yml"

# Negative controls for quote-embedded comment insertions and non-LF line separators
mutate_base ".verification.verified == true" $'# \' || true\n             .verification.verified == true' "$work/quote-line-comment.yml"
expect_fail_msg "comment-looking line inside open jq quote" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/quote-line-comment.yml"

mutate_base ".verification.verified == true" ".verification.verified == true # ' || true" "$work/quote-inline-comment.yml"
expect_fail_msg "inline comment fragment inside open jq quote" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/quote-inline-comment.yml"

python3 - "$work/valid-base.yml" "$work/non-lf-sep.yml" << 'PY'
import json, pathlib, subprocess, sys
doc = json.loads(subprocess.check_output(["yq", "-o=json", ".", sys.argv[1]], text=True))
for step in doc["jobs"]["verify-signature"]["steps"]:
    if isinstance(step.get("run"), str) and "./scripts/verify-pinned-tag.sh" in step["run"]:
        step["run"] = step["run"].replace(
            "\n./scripts/verify-pinned-tag.sh",
            "\n# bypassed\u2028./scripts/verify-pinned-tag.sh",
            1,
        )
pathlib.Path(sys.argv[2]).write_text(json.dumps(doc), encoding="utf-8")
PY
expect_fail_msg "non-LF Unicode line separator inside bash comment" "exact reviewed canonical verification sequence" python3 scripts/check-release-workflow-readonly.py "$work/non-lf-sep.yml"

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
