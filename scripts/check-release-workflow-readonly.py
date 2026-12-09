#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Verify .github/workflows/release.yml enforces PDR-0010 read-only CI posture."""

from __future__ import annotations

import json
import pathlib
import re
import shutil
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
DEFAULT_WF = ROOT / ".github" / "workflows" / "release.yml"
EXPECTED_TAG_IF = "startsWith(github.ref, 'refs/tags/v')"

# Exact canonical active shell lines for the two reviewed verify-signature run steps.
# Matching the exact closed sequence prevents execution-context bypasses (conditionals,
# uncalled functions, heredocs, errexit suppression, or extra commands).
EXPECTED_DECERNOR_INSTALL_LINES = (
    "set -euo pipefail",
    'tool_dir="$(mktemp -d "$RUNNER_TEMP/decernor.XXXXXX")"',
    'NAMELENS_NAMELENS_DECERNOR_BIN="$(./scripts/ci-install-decernor.sh "$tool_dir")"',
    'case "$NAMELENS_NAMELENS_DECERNOR_BIN" in',
    "*$'\\n'*) echo \"error: Decernor install printed extra stdout\" >&2; exit 1 ;;",
    "esac",
    'echo "NAMELENS_NAMELENS_DECERNOR_BIN=$NAMELENS_NAMELENS_DECERNOR_BIN" >>"$GITHUB_ENV"',
)

EXPECTED_VERIFY_STEP_LINES = (
    "set -euo pipefail",
    'test -x "${NAMELENS_NAMELENS_DECERNOR_BIN:?NAMELENS_NAMELENS_DECERNOR_BIN required}"',
    "./scripts/release-restore-tag-ref.sh",
    "NAMELENS_NAMELENS_REQUIRE_TAG=1 ./scripts/release-guard-tag-version.sh",
    "./scripts/verify-pinned-tag.sh",
    "./scripts/release-verify-committed-anchors.sh",
    'EXPECTED_OBJECT="$(git rev-parse "refs/tags/$NAMELENS_NAMELENS_RELEASE_TAG")"',
    'tag_json="$(gh api "repos/namelens/namelens/git/tags/$EXPECTED_OBJECT")"',
    'jq -e --arg tag "$NAMELENS_NAMELENS_RELEASE_TAG" --arg commit "$(git rev-parse HEAD)" \\',
    '\'.tag == $tag and .object.type == "commit" and .object.sha == $commit and',
    '.verification.verified == true and .verification.reason == "valid"\' \\',
    '<<<"$tag_json" >/dev/null',
    "{",
    "printf 'commit=%s\\n' \"$(git rev-parse HEAD)\"",
    "printf 'tag_object=%s\\n' \"$EXPECTED_OBJECT\"",
    "printf 'version=%s\\n' \"$(cat VERSION)\"",
    '} >>"$GITHUB_OUTPUT"',
)


def parse_yaml(path: pathlib.Path) -> object:
    try:
        import yaml  # type: ignore[import-not-found]
    except ModuleNotFoundError:
        yaml = None
    if yaml is not None:
        return yaml.safe_load(path.read_text(encoding="utf-8"))
    yq = shutil.which("yq")
    if not yq:
        raise RuntimeError("neither PyYAML nor yq is available to parse workflow YAML")
    proc = subprocess.run(
        [yq, "-o=json", ".", str(path)],
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"yq failed to parse {path}: {proc.stderr.strip()}")
    return json.loads(proc.stdout)


def check_permissions(scope: str, perms: object, errors: list[str]) -> None:
    if not isinstance(perms, dict) or perms != {"contents": "read"}:
        errors.append(
            f"{scope}: permissions must be exactly {{contents: read}}, got {perms!r}"
        )


def check_no_continue_on_error(scope: str, obj: dict, errors: list[str]) -> None:
    if "continue-on-error" in obj and obj["continue-on-error"] is not False:
        errors.append(
            f"{scope}: continue-on-error must be absent or literal false, got {obj['continue-on-error']!r}"
        )


def active_shell_lines(script: str) -> tuple[str, ...]:
    lines: list[str] = []
    for raw in script.splitlines():
        stripped = raw.strip()
        if not stripped or stripped.startswith("#"):
            continue
        code = re.split(r"\s+#", stripped, maxsplit=1)[0].strip()
        if code:
            lines.append(code)
    return tuple(lines)


def check_workflow(path: pathlib.Path) -> list[str]:
    errors: list[str] = []
    if path.is_symlink() or not path.is_file():
        return [f"release workflow missing or not a regular file: {path}"]
    try:
        doc = parse_yaml(path)
    except Exception as exc:
        return [f"YAML parse error in {path}: {exc}"]
    if not isinstance(doc, dict):
        return [f"{path}: root must be a mapping"]

    check_permissions("workflow", doc.get("permissions"), errors)

    defaults = doc.get("defaults")
    if (
        not isinstance(defaults, dict)
        or not isinstance(defaults.get("run"), dict)
        or defaults["run"].get("shell") != "bash"
    ):
        errors.append("workflow: defaults.run.shell must be 'bash'")

    jobs = doc.get("jobs")
    if not isinstance(jobs, dict) or not jobs:
        return errors + [f"{path}: workflow must define jobs"]

    if "verify-signature" not in jobs:
        errors.append("release workflow must define verify-signature job")

    for job_id, job in jobs.items():
        if not isinstance(job, dict):
            errors.append(f"jobs.{job_id}: must be a mapping")
            continue
        check_permissions(f"jobs.{job_id}", job.get("permissions"), errors)
        check_no_continue_on_error(f"jobs.{job_id}", job, errors)
        if job.get("if") != EXPECTED_TAG_IF:
            errors.append(
                f"jobs.{job_id}: if condition must be {EXPECTED_TAG_IF!r}, got {job.get('if')!r}"
            )

        steps = job.get("steps")
        if not isinstance(steps, list) or not steps:
            errors.append(f"jobs.{job_id}: must define at least one step")
            steps = []

        if job_id == "verify-signature":
            if "defaults" in job:
                errors.append(
                    "jobs.verify-signature: job-level defaults/shell overrides are forbidden"
                )
            run_steps: list[tuple[str, ...]] = []
            for idx, step in enumerate(steps):
                if not isinstance(step, dict):
                    errors.append(
                        f"jobs.verify-signature.steps[{idx}]: must be a mapping"
                    )
                    continue
                if "if" in step:
                    errors.append(
                        f"jobs.verify-signature.steps[{idx}]: conditional step skipping is forbidden"
                    )
                if "shell" in step:
                    errors.append(
                        f"jobs.verify-signature.steps[{idx}]: step-level shell override is forbidden"
                    )
                run = step.get("run")
                if isinstance(run, str):
                    run_steps.append(active_shell_lines(run))
            expected_run_steps = [
                EXPECTED_DECERNOR_INSTALL_LINES,
                EXPECTED_VERIFY_STEP_LINES,
            ]
            if run_steps != expected_run_steps:
                errors.append(
                    "jobs.verify-signature: run steps must match the exact reviewed canonical verification sequence"
                )
        else:
            needs = job.get("needs")
            needs_list = (
                [needs]
                if isinstance(needs, str)
                else (needs if isinstance(needs, list) else [])
            )
            if "verify-signature" not in needs_list:
                errors.append(
                    f"jobs.{job_id}: must depend on verify-signature via needs"
                )

        for idx, step in enumerate(steps):
            if not isinstance(step, dict):
                continue
            check_no_continue_on_error(f"jobs.{job_id}.steps[{idx}]", step, errors)
            uses = step.get("uses")
            if isinstance(uses, str) and "gh-release" in uses.lower():
                errors.append(
                    f"jobs.{job_id}.steps[{idx}]: forbidden release-publishing action {uses!r}"
                )
            run = step.get("run")
            if isinstance(run, str):
                lowered = "\n".join(active_shell_lines(run)).lower()
                for forbidden in (
                    "gh release create",
                    "gh release upload",
                    "gh release edit",
                ):
                    if forbidden in lowered:
                        errors.append(
                            f"jobs.{job_id}.steps[{idx}]: forbidden release mutation command {forbidden!r}"
                        )

    return errors


def main() -> None:
    target = pathlib.Path(sys.argv[1]) if len(sys.argv) > 1 else DEFAULT_WF
    errors = check_workflow(target)
    if errors:
        for err in errors:
            print(f"error: {err}", file=sys.stderr)
        sys.exit(1)
    print(f"[ok] {target} satisfies PDR-0010 read-only CI posture")


if __name__ == "__main__":
    main()
