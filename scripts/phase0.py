#!/usr/bin/env python3
"""Offline Linux media checks. Only explicitly supplied, authorized local inputs."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import resource
import subprocess as sp
import sys
import tempfile
import time
from fractions import Fraction

VERSION = "7.1.1"
FF = ["ffmpeg", "-nostdin", "-v", "error", "-xerror"]
VIDEO = ["-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
         "-flags", "+cgop", "-force_key_frames", "expr:gte(t,n_forced*2)"]
HLS = ["-hls_time", "2", "-hls_playlist_type", "event",
       "-hls_flags", "independent_segments+temp_file", "-hls_segment_filename",
       "seg_%05d.ts", "index.m3u8"]


class Failed(Exception):
    pass


def require(cond, reason):
    if not cond:
        raise Failed(reason)


def command(args, *, cwd=None, timeout=90):
    # Never echo input paths, key material, tool output or the command line on error.
    result = sp.run(args, cwd=cwd, stdout=sp.PIPE, stderr=sp.DEVNULL, timeout=timeout)
    require(result.returncode == 0, args[0] + "_failed")
    return result.stdout


def check_versions():
    for tool in ("ffmpeg", "ffprobe"):
        version = command([tool, "-version"]).split()[2].decode()
        require(version.split("-")[0] == VERSION, "expected_" + tool + "_" + VERSION)


def probe(path, opts=()):
    info = json.loads(command(["ffprobe", "-v", "error", "-show_streams", "-show_format",
                               "-of", "json", *opts, str(path)]))
    def stream(kind):
        return next((s for s in info["streams"] if s["codec_type"] == kind), {})
    v, a = stream("video"), stream("audio")
    require(v, "no_video")
    return dict(video=v["codec_name"], pixel=v["pix_fmt"], fps=float(Fraction(v["avg_frame_rate"])),
                audio=a.get("codec_name"), profile=a.get("profile"), channels=a.get("channels"),
                rate=a.get("sample_rate"), seconds=float(info["format"]["duration"]))


def audio_copy(info):
    return info["audio"] == "aac" and info["profile"] == "LC" and info["channels"] in (1, 2)


def hls_args(info):
    audio = ["-c:a", "copy"] if audio_copy(info) else [
        "-c:a", "aac", "-profile:a", "aac_low", "-ar", "48000", "-ac", "2"]
    return VIDEO + audio + HLS


def playlist(folder):
    path = folder / "index.m3u8"
    if not path.is_file():
        return [], False
    body = path.read_text()
    segs = [(float(d), folder / name) for d, name in
            re.findall(r"#EXTINF:([0-9.]+),[^\n]*\n(seg_\d+\.ts)", body)]
    if segs:
        require("#EXT-X-PLAYLIST-TYPE:EVENT" in body and "#EXT-X-INDEPENDENT-SEGMENTS" in body,
                "playlist_flags")
        require(segs[-1][1].is_file() and segs[-1][1].stat().st_size, "segment_not_ready")
    return segs, "#EXT-X-ENDLIST" in body


def validate_hls(folder, source):
    segments, ended = playlist(folder)
    require(segments and ended, "incomplete_hls")
    output = probe(folder / "index.m3u8")
    require(output["video"] == "h264" and output["pixel"] == "yuv420p", "video_format")
    if source["audio"]:
        require(audio_copy(output), "audio_format")
        if not audio_copy(source):
            require(output["rate"] == "48000" and output["channels"] == 2, "audio_fallback")
    else:
        require(not output["audio"], "unexpected_audio")
    tol = 1 / source["fps"] + 0.002
    for i, (duration, path) in enumerate(segments):
        require(0 < duration <= 2 + tol and (i == len(segments)-1 or duration >= 2 - tol),
                "segment_duration")
        flags = command(["ffprobe", "-v", "error", "-select_streams", "v:0",
                         "-read_intervals", "%+#1", "-show_entries", "packet=flags",
                         "-of", "csv=p=0", str(path)])
        require(flags.startswith(b"K"), "non_keyframe")
    require(abs(sum(d for d, _ in segments) - source["seconds"]) < max(0.5, tol), "truncated")
    command(FF + ["-i", "index.m3u8", "-f", "null", "-"], cwd=folder)
    return dict(output=output, segments=len(segments), independent=True)


def input_args(path, key):
    require(path.is_file() and 0 < path.stat().st_size <= 64 << 20, "input_size")
    # FFmpeg 7.1.1 accepts this demuxer option only via argv. Run in a private PID namespace.
    opts = ["-protocol_whitelist", "file", "-f", "mov"]
    if key:
        require(key.is_file() and key.stat().st_size == 32 and
                re.fullmatch(rb"[0-9a-fA-F]{32}", key.read_bytes()), "invalid_key_file")
        opts += ["-decryption_key", key.read_text()]
    return opts


def verify(args):
    src = args.input.resolve()
    key = args.key.resolve() if args.key else None
    opts = input_args(src, key)
    require(not args.expect_rejection or (key and args.encrypted), "negative_needs_wrong_key")
    require(bool(key) == args.encrypted, "key_required_only_for_encrypted_input")
    info = probe(src, opts)
    base = FF + opts + ["-i", str(src), "-map", "0:v:0", "-map", "0:a:0?"]
    result = dict(kind="compatibility", source=info, encrypted=args.encrypted,
                  sample_sha256=hashlib.sha256(src.read_bytes()).hexdigest())
    if args.expect_rejection:
        # Only a decode failure counts. Environment and metadata errors fail the check.
        ret = sp.run(base + ["-f", "null", "-"], stdout=sp.DEVNULL,
                     stderr=sp.DEVNULL, timeout=90)
        require(ret.returncode > 0, "negative_not_rejected")
        return dict(result, rejected=True, passed=True)
    with tempfile.TemporaryDirectory() as tmp:
        folder = Path(tmp)
        if args.l2:
            command(base + ["-c", "copy", "-movflags", "+faststart", "out.mp4"], cwd=folder)
            mp4 = folder / "out.mp4"
            copied = probe(mp4)
            require(all(copied[k] == info[k] for k in ("video", "audio", "pixel")), "l2_codec")
            data = mp4.read_bytes()
            require(0 < data.find(b"moov") < data.find(b"mdat"), "faststart")
            command(FF + ["-i", "out.mp4", "-f", "null", "-"], cwd=folder)
            result["l2"] = copied
        command(base + hls_args(info), cwd=folder, timeout=300)
        result["l3"] = validate_hls(folder, info)
        if args.keep:
            import shutil
            shutil.copytree(folder, args.keep)
    return dict(result, passed=True)


def usage():
    r = resource.getrusage(resource.RUSAGE_CHILDREN)
    return r.ru_utime + r.ru_stime


def measure(src, info, count, timeout, reserve):
    require(Path("/proc/self/statm").exists(), "linux_proc_required")
    opts = input_args(src, None)
    cmd = FF + opts + ["-i", str(src), "-map", "0:v:0", "-map", "0:a:0?"] + hls_args(info)
    rows = []
    peak = 0
    with tempfile.TemporaryDirectory() as temp:
        initial = usage()
        try:
            for i in range(count):
                folder = Path(temp) / str(i)
                folder.mkdir()
                start = time.monotonic()
                child = sp.Popen(cmd, cwd=folder, stdout=sp.DEVNULL, stderr=sp.DEVNULL)
                rows.append((child, folder, start, {}))
            while True:
                rss = 0
                for child, folder, start, row in rows:
                    if "total_s" in row:
                        continue
                    status = child.poll()
                    elapsed = time.monotonic() - start
                    require(elapsed <= timeout, "encode_timeout")
                    if status is None:
                        try:
                            pages = Path(f"/proc/{child.pid}/statm").read_text().split()
                            if pages:
                                rss += int(pages[1]) * os.sysconf("SC_PAGE_SIZE")
                        except FileNotFoundError:
                            pass
                    require(status in (None, 0), "encode_failed")
                    if "at90_s" not in row:
                        segs, _ = playlist(folder)
                        if segs:
                            row.setdefault("first_s", elapsed)
                            if sum(d for d, _ in segs) > 90:
                                row["at90_s"] = elapsed
                                row["wait90_s"] = elapsed - row["first_s"]
                                row["slow_resume"] = row["wait90_s"] > 30
                    if status == 0:
                        require("at90_s" in row, "missing_90s_segment")
                        row["total_s"] = elapsed
                        row["speed"] = info["seconds"] / elapsed
                peak = max(peak, rss)
                if all("total_s" in row for *_, row in rows):
                    break
                time.sleep(0.025)
            wall = time.monotonic() - rows[0][2]
            cpu = usage() - initial
        finally:
            for child, *_ in rows:
                if child.poll() is None:
                    child.kill()
                child.wait()
        for _, folder, _, row in rows:
            row.update(validate_hls(folder, info))
    passed = 0 < peak <= (2048 - reserve) * 1048576 and all(row["speed"] >= 1 for *_, row in rows)
    return dict(lanes=[row for *_, row in rows], peak_rss_bytes=peak, cpu_seconds=cpu,
                cpu_percent=100*cpu/wall, passed=passed)


def limit(name):
    path = Path("/sys/fs/cgroup") / name
    return path.read_text().strip() if path.exists() else None


def baseline(args):
    src = args.input.resolve()
    info = probe(src, input_args(src, None))
    require(info["seconds"] > 90, "must_exceed_90s")
    require(0 < args.reserve_mib < 2048 and args.timeout > 0, "invalid_limits")
    if args.regression:
        digest = hashlib.sha256(src.read_bytes()).hexdigest()
        require(digest == "3aa0442abd8171ff14b702ac534fe021b34003a14b4ba009430e63d9aed5df52",
                "sample_mismatch")
        require(args.reserve_mib == 512 and args.timeout == 300, "limits_mismatch")
        run = measure(src, info, 1, args.timeout, args.reserve_mib)
        lane = run["lanes"][0]
        passed = (run["passed"] and lane["first_s"] <= 1.955 and
                  lane["wait90_s"] <= 63.755 and lane["speed"] >= 1.344)
        return dict(kind="regression", sample_sha256=digest, run=run, passed=passed,
                    cpu_max=limit("cpu.max"), memory_max=limit("memory.max"))
    runs = {}
    for count in (1, 2):
        try:
            runs[str(count)] = measure(src, info, count, args.timeout, args.reserve_mib)
        except (Failed, sp.TimeoutExpired) as exc:
            runs[str(count)] = dict(passed=False, error=str(exc) if isinstance(exc, Failed) else "timeout")
    # A failed dual run requires an explicit single-lane retest, not a silent downgrade.
    if args.lanes == 1:
        runs["retest"] = measure(src, info, 1, args.timeout, args.reserve_mib)
    active = runs["retest" if args.lanes == 1 else "2"]
    passed = runs["1"]["passed"] and active["passed"]
    thresholds = None
    if passed:
        # Initial regression tolerances are explicit, not measurements of browser seek time.
        thresholds = dict(first_s_max=1.2*max(r["first_s"] for r in active["lanes"]),
                          wait90_s_max=1.2*max(r["wait90_s"] for r in active["lanes"]),
                          speed_min=max(1.0, 0.8*min(r["speed"] for r in active["lanes"])),
                          peak_rss_bytes_max=(2048-args.reserve_mib)*1048576)
    return dict(kind="baseline", regression=thresholds, source=info, sample_sha256=hashlib.sha256(src.read_bytes()).hexdigest(),
                platform=platform.system()+"-"+platform.machine(), affinity_cpus=len(os.sched_getaffinity(0)),
                cpu_max=limit("cpu.max"), memory_max=limit("memory.max"),
                parameters=hls_args(info), reserve_mib=args.reserve_mib, timeout_s=args.timeout,
                lanes=args.lanes, runs=runs, passed=passed)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    commands = ap.add_subparsers(dest="action", required=True)
    v = commands.add_parser("verify")
    v.add_argument("input", type=Path)
    v.add_argument("--encrypted", action="store_true")
    v.add_argument("--key", type=Path)
    v.add_argument("--expect-rejection", action="store_true")
    v.add_argument("--l2", action="store_true")
    v.add_argument("--keep", type=Path, help="new private folder for manual playback review")
    b = commands.add_parser("baseline")
    b.add_argument("input", type=Path)
    b.add_argument("--reserve-mib", type=int, default=512)
    b.add_argument("--timeout", type=int, default=300)
    b.add_argument("--regression", action="store_true", help="check the Phase 0 target portrait baseline (single lane)")
    b.add_argument("--lanes", type=int, choices=(1, 2), default=2)
    args = ap.parse_args()
    os.umask(0o077)
    try:
        check_versions()
        result = verify(args) if args.action == "verify" else baseline(args)
        result["ffmpeg"] = VERSION
    except Failed as e:
        result = dict(passed=False, error=str(e))
    except (ValueError, OSError, KeyError, ZeroDivisionError, sp.TimeoutExpired) as e:
        result = dict(passed=False, error=type(e).__name__)
    print(json.dumps(result, allow_nan=False))
    return 0 if result["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
