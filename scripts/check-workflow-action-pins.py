#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Verify every GitHub Actions `uses:` reference is pinned to a 40-char commit SHA."""

from __future__ import annotations

import json
import pathlib
import re
import shutil
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
SHA_PIN_RE = re.compile(r"^[^@\s]+@[0-9a-f]{40}$")


def parse_yaml_file(path: pathlib.Path) -> object:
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


def check_uses_ref(wf_name: str, loc: str, ref: object, errors: list[str]) -> None:
    if not isinstance(ref, str) or not ref.strip():
        errors.append(f"{wf_name}:{loc}: invalid uses value: {ref!r}")
        return
    ref = ref.strip()
    if ref.startswith("./"):
        return
    if not SHA_PIN_RE.match(ref):
        errors.append(f"{wf_name}:{loc}: unpinned action reference: {ref}")


def check_dir(workflows_dir: pathlib.Path) -> list[str]:
    errors: list[str] = []
    files = sorted(
        p
        for p in workflows_dir.iterdir()
        if p.is_file() and p.suffix in (".yml", ".yaml")
    )
    if not files:
        return [f"no workflow files found in {workflows_dir}"]
    for wf in files:
        try:
            doc = parse_yaml_file(wf)
        except Exception as exc:
            errors.append(f"{wf.name}: YAML parse error: {exc}")
            continue
        if not isinstance(doc, dict):
            errors.append(f"{wf.name}: workflow root must be a mapping")
            continue
        jobs = doc.get("jobs")
        if not isinstance(jobs, dict) or not jobs:
            errors.append(f"{wf.name}: workflow must define jobs")
            continue
        for job_id, job in jobs.items():
            if not isinstance(job, dict):
                continue
            if "uses" in job:
                check_uses_ref(wf.name, f"jobs.{job_id}.uses", job["uses"], errors)
            steps = job.get("steps")
            if isinstance(steps, list):
                for idx, step in enumerate(steps):
                    if isinstance(step, dict) and "uses" in step:
                        check_uses_ref(
                            wf.name,
                            f"jobs.{job_id}.steps[{idx}].uses",
                            step["uses"],
                            errors,
                        )
    return errors


def main() -> None:
    target = (
        pathlib.Path(sys.argv[1])
        if len(sys.argv) > 1
        else ROOT / ".github" / "workflows"
    )
    errors = check_dir(target)
    if errors:
        for err in errors:
            print(f"error: {err}", file=sys.stderr)
        sys.exit(1)
    print(f"[ok] all workflow actions in {target} are pinned to 40-char commit SHAs")


if __name__ == "__main__":
    main()
