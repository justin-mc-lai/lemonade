#!/usr/bin/env python3
"""lemonade OpenSpec route/spec gate.

Runs strict OpenSpec validation and checks docs/app/roadmap.md plus
openspec/approvals/<change>.tsv. Human approval rows are never fabricated:
this project's authorized automated flow records `auto_approve` rows with
mode=automated and human_approved=false. `auto_approve` is accepted only for
`approved`/`delivered`/`verified` rows, never for archive/release phases.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import subprocess
import sys
from pathlib import Path

STATUSES = ("planned", "spec_review", "approved", "delivered", "verified", "archived", "released")
HEADER = ("ts", "phase", "operator", "change_sha256", "validate", "evidence", "note")
COLUMNS = ("change", "capabilities", "depends_on", "milestone", "acceptance", "status")


def sha256_change(root: Path) -> str:
    h = hashlib.sha256()
    for p in sorted(x for x in root.rglob("*") if x.is_file()):
        rel = p.relative_to(root)
        if rel.name in ("tasks.md", ".openspec.yaml"):
            continue
        h.update(str(rel).encode() + b"\0")
        h.update(p.read_bytes())
    return h.hexdigest()


def split_row(line: str) -> list[str]:
    return [c.strip() for c in line.strip().strip("|").split("|")]


def parse_roadmap(path: Path) -> tuple[list[dict[str, str]], list[str]]:
    issues: list[str] = []
    lines = path.read_text(encoding="utf-8").splitlines()
    i = 0
    while i < len(lines):
        if not lines[i].strip().startswith("|"):
            i += 1
            continue
        block = []
        while i < len(lines) and lines[i].strip().startswith("|"):
            block.append(lines[i])
            i += 1
        header = split_row(block[0])
        if "change" not in header or "status" not in header:
            continue
        missing = [c for c in COLUMNS if c not in header]
        if missing:
            issues.append(f"{path}: roadmap header missing {', '.join(missing)}")
            return [], issues
        rows = []
        for line in block[1:]:
            cells = split_row(line)
            if all(set(c) <= {"-", ":", " "} for c in cells):
                continue
            if len(cells) != len(header):
                issues.append(f"{path}: expected {len(header)} cells, got {len(cells)}")
                continue
            row = dict(zip(header, cells))
            if row.get("change") and row["change"] != "-":
                rows.append(row)
        return rows, issues
    issues.append(f"{path}: no roadmap table found")
    return [], issues


def read_approvals(path: Path) -> tuple[list[dict[str, str]], list[str]]:
    if not path.is_file():
        return [], [f"approval record missing: {path}"]
    lines = [l for l in path.read_text(encoding="utf-8").splitlines() if l.strip()]
    if not lines:
        return [], [f"approval record empty: {path}"]
    header = lines[0].split("\t")
    missing = [c for c in HEADER if c not in header]
    if missing:
        return [], [f"{path}: header missing {', '.join(missing)}"]
    rows, issues = [], []
    for n, line in enumerate(lines[1:], 2):
        cells = line.split("\t")
        if len(cells) != len(header):
            issues.append(f"{path}:{n}: expected {len(header)} tab-separated cells")
            continue
        rows.append(dict(zip(header, cells)))
    return rows, issues


def latest(rows: list[dict[str, str]], phase: str) -> dict[str, str] | None:
    matches = [r for r in rows if r.get("phase") == phase]
    return matches[-1] if matches else None


def is_automated(row: dict[str, str]) -> bool:
    note = (row.get("note", "") + " " + row.get("evidence", "")).lower()
    return (
        "mode=automated" in note
        and "human_approved=false" in note
        and row.get("operator", "").lower().startswith("verifier:")
    )


def check(repo: Path, validate: bool) -> list[str]:
    issues: list[str] = []
    roadmap = repo / "docs/app/roadmap.md"
    openspec = repo / "openspec"
    rows, errs = parse_roadmap(roadmap)
    issues.extend(errs)
    names = {r.get("change", "") for r in rows}
    for row in rows:
        change = row.get("change", "")
        status = row.get("status", "")
        where = f"{roadmap}: {change or '<missing>'}"
        if status not in STATUSES:
            issues.append(f"{where}: invalid status {status!r}")
            continue
        for dep in [d.strip() for d in row.get("depends_on", "").split(",") if d.strip() and d.strip() != "-"]:
            if dep not in names:
                issues.append(f"{where}: unknown dependency {dep}")
        if status == "planned":
            continue
        change_dir = openspec / "changes" / change
        if not change_dir.is_dir():
            issues.append(f"{where}: change directory missing: {change_dir}")
            continue
        if validate:
            res = subprocess.run(
                ["openspec", "validate", change, "--strict"],
                cwd=str(repo), capture_output=True, text=True, check=False,
            )
            if res.returncode != 0:
                issues.append(f"{where}: openspec validate --strict failed: {(res.stdout + res.stderr).strip()}")
        current = sha256_change(change_dir)
        approvals, aerrs = read_approvals(openspec / "approvals" / f"{change}.tsv")
        issues.extend(aerrs)
        if aerrs:
            continue
        plan = latest(approvals, "plan_review")
        if plan is None:
            issues.append(f"{where}: missing plan_review row")
        else:
            if not plan.get("evidence", "").strip() or plan.get("evidence") in ("-", ""):
                issues.append(f"{where}: plan_review needs evidence pointer")
            if plan.get("change_sha256") != current:
                issues.append(f"{where}: plan_review hash stale ({plan.get('change_sha256','')[:12]} != {current[:12]})")
        if status in ("approved", "delivered", "verified"):
            human = latest(approvals, "human_approve")
            auto = latest(approvals, "auto_approve")
            human_ok = bool(
                human
                and human.get("operator", "").strip().lower() not in ("", "agent")
                and not human.get("operator", "").strip().lower().startswith("agent")
                and human.get("change_sha256") == current
            )
            auto_ok = bool(
                auto
                and is_automated(auto)
                and auto.get("change_sha256") == current
                and auto.get("validate", "").upper().startswith("PASS")
                and auto.get("evidence", "").strip() not in ("", "-")
            )
            if not human_ok and not auto_ok:
                issues.append(
                    f"{where}: status {status} needs current human_approve or verifier auto_approve "
                    f"(mode=automated, human_approved=false, matching hash)"
                )
            if auto and human and auto.get("change_sha256") == current and human.get("change_sha256") == current:
                issues.append(f"{where}: both auto_approve and human_approve present; choose the real flow")
        if status == "verified":
            verify = latest(approvals, "verify")
            if verify is None:
                issues.append(f"{where}: status verified needs verify row")
            else:
                if verify.get("evidence", "").strip() in ("", "-"):
                    issues.append(f"{where}: verify needs evidence pointer")
                if verify.get("change_sha256") != current:
                    issues.append(f"{where}: verify hash stale")
        if status in ("archived", "released"):
            for phase in ("accept", "archive") + (("release",) if status == "released" else ()):
                rec = latest(approvals, phase)
                if rec is None:
                    issues.append(f"{where}: status {status} needs {phase} row")
                elif phase in ("accept", "archive") and rec.get("operator", "").strip().lower().startswith("agent"):
                    issues.append(f"{where}: {phase} needs a human operator")
    return issues


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--repo", default=".")
    ap.add_argument("--no-validate", action="store_true")
    args = ap.parse_args()
    issues = check(Path(args.repo).resolve(), not args.no_validate)
    for issue in issues:
        print(issue)
    if issues:
        print(f"{len(issues)} issue(s)")
        return 1
    print("lemonade openspec gate passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
