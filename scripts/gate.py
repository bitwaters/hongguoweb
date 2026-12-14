#!/usr/bin/env python3
"""Evaluate one target-host report directory. No network or privileged actions."""
import argparse
import json
from pathlib import Path
from phase0 import VERSION


def load(path):
    try:
        obj = json.loads(path.read_text())
        return obj if isinstance(obj, dict) else {}
    except (OSError, ValueError):
        return {}


def upstream(report):
    if report.get("upstream_passed") is not True:
        return False
    groups = report["groups"]
    if [g["name"] for g in groups] != ["serial", "parallel"]:
        return False
    total = 0
    for i, group in enumerate(groups):
        rows = group["samples"]
        if len(rows) != 10:
            return False
        for j, row in enumerate(rows):
            lane = 1 + j // 5 if i else 0
            if row["index"] != 10*i+j+1 or row["lane"] != lane:
                return False
            if row.get("failure") == "cancelled":
                return False
            if (not row.get("failure") and row["api"] == row["cdn"] == "ok"
                    and 0 <= row["elapsed_ms"] < 15000 and row["selected"]["container"] == "mp4"):
                total += 1
    return total == report["success"] and total >= 19


def media(reports):
    if not reports or not all(r.get("kind") == "compatibility" and r.get("passed") is True
                              and r.get("ffmpeg") == VERSION for r in reports):
        return False
    positive = [r for r in reports if r.get("l3", {}).get("independent")]
    protected = {r["sample_sha256"] for r in positive if r["encrypted"] and r.get("l2")
                 and r["source"]["video"] == "hevc"}
    return (any(r.get("rejected") and r["sample_sha256"] in protected for r in reports)
            and any(not r["encrypted"] for r in positive)
            and any("10" in r["source"]["pixel"] for r in positive)
            and any(r["source"]["audio"] and (r["source"]["audio"] != "aac"
                    or r["source"]["profile"] != "LC" or r["source"]["channels"] > 2)
                    for r in positive)
            and any(r["source"]["video"] == "vvc" for r in positive))


def resources(report):
    if (report.get("passed") is not True or report["kind"] != "baseline"
            or report["ffmpeg"] != VERSION or report["platform"] != "Linux-x86_64"
            or report["source"]["seconds"] <= 90 or report["timeout_s"] <= 0):
        return False
    n, runs, reserve = report["lanes"], report["runs"], report["reserve_mib"]
    if n not in (1, 2) or not 0 < reserve < 2048 or "passed" not in runs["2"]:
        return False
    for key, expected in [("1", 1), ("2" if n == 2 else "retest", n)]:
        run = runs[key]
        if (run["passed"] is not True or len(run["lanes"]) != expected or run["cpu_seconds"] <= 0
                or not 0 < run["peak_rss_bytes"] <= (2048-reserve)*1048576):
            return False
        for row in run["lanes"]:
            if not (row["speed"] >= 1 and row["independent"] and
                    0 < row["first_s"] <= row["at90_s"] <= row["total_s"] <= report["timeout_s"]):
                return False
    return True


def evaluate(folder):
    review = load(folder / "review.json")
    checks = {
        "upstream": (upstream, load(folder / "upstream.json")),
        "compatibility": (media, [load(f) for f in folder.glob("media-*.json")]),
        "resources": (resources, load(folder / "baseline.json")),
    }
    status = {}
    for name, (check, data) in checks.items():
        try:
            status[name] = bool(check(data))
        except (KeyError, TypeError, AttributeError, ValueError):
            status[name] = False
    # Automation cannot establish authorization, host identity, or audible/visible quality.
    status["manual_review"] = all(review.get(k) is True for k in (
        "authorized_target_run", "picture_and_audio_checked", "limits_and_resume_reviewed"))
    return {"checks": status, "phase1_ready": all(status.values())}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    result = evaluate(parser.parse_args().folder)
    print(json.dumps(result))
    raise SystemExit(0 if result["phase1_ready"] else 1)
