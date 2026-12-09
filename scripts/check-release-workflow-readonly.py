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
REQUIRED_VERIFY_MARKERS = (
    "ci-install-decernor.sh",
    "release-restore-tag-ref.sh",
    "release-guard-tag-version.sh",
    "verify-pinned-tag.sh",
    "release-verify-committed-anchors.sh",
)
EXPECTED_TAG_IF = "startsWith(github.ref, 'refs/tags/v')"
FORBIDDEN_BUILD_IF_RE = re.compile(
    r"\b(?:always|failure|cancelled)\s*\(", re.IGNORECASE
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


def strip_shell_comments(script: str) -> str:
    active: list[str] = []
    for line in script.splitlines():
        stripped = line.lstrip()
        if not stripped or stripped.startswith("#"):
            continue
        # Strip inline trailing comments preceded by whitespace
        code = re.split(r"\s+#", stripped, maxsplit=1)[0]
        if code.strip():
            active.append(code)
    return "\n".join(active)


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

        steps = job.get("steps")
        if not isinstance(steps, list) or not steps:
            errors.append(f"jobs.{job_id}: must define at least one step")
            steps = []

        if job_id == "verify-signature":
            if job.get("if") != EXPECTED_TAG_IF:
                errors.append(
                    f"jobs.verify-signature: if condition must be {EXPECTED_TAG_IF!r}, got {job.get('if')!r}"
                )
            active_runs: list[str] = []
            for idx, step in enumerate(steps):
                if not isinstance(step, dict):
                    continue
                if "if" in step:
                    errors.append(
                        f"jobs.verify-signature.steps[{idx}]: conditional step skipping is forbidden"
                    )
                if isinstance(step.get("run"), str):
                    active_runs.append(strip_shell_comments(step["run"]))
            combined_active = "\n".join(active_runs)
            for marker in REQUIRED_VERIFY_MARKERS:
                if marker not in combined_active:
                    errors.append(
                        f"jobs.verify-signature: missing executable verification step {marker!r}"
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
            if isinstance(job.get("if"), str) and FORBIDDEN_BUILD_IF_RE.search(
                job["if"]
            ):
                errors.append(
                    f"jobs.{job_id}: if condition must not bypass dependency failure ({job['if']!r})"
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
                lowered = strip_shell_comments(run).lower()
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
