import json
import tempfile
import unittest
from pathlib import Path
from gate import evaluate, VERSION


class GateTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.folder = Path(tmp.name)

    def save(self, name, obj):
        (self.folder / (name + ".json")).write_text(json.dumps(obj))

    def test_joint_gate(self):
        groups = []
        for i, name in enumerate(("serial", "parallel")):
            rows = [dict(index=i*10+j+1, lane=(1+j//5 if i else 0), api="ok", cdn="ok",
                         elapsed_ms=200, selected=dict(container="mp4")) for j in range(10)]
            groups.append(dict(name=name, samples=rows))
        self.save("upstream", dict(groups=groups, upstream_passed=True, success=20))
        self.assertTrue(evaluate(self.folder)["checks"]["upstream"])
        self.assertFalse(evaluate(self.folder)["phase1_ready"])
        common = dict(kind="compatibility", ffmpeg=VERSION, passed=True)
        self.save("media-positive", dict(common, sample_sha256="a", encrypted=True,
                  source=dict(video="hevc", pixel="yuv420p10le", audio="aac", profile="LC", channels=2),
                  l2={"video": "hevc"}, l3=dict(independent=True)))
        self.save("media-negative", dict(common, sample_sha256="a", rejected=True))
        self.save("media-vvc", dict(common, encrypted=False, source=dict(video="vvc", pixel="yuv420p",
                  audio="ac3"), l3=dict(independent=True)))
        lane = dict(first_s=1, at90_s=50, total_s=52, speed=1.8, independent=True)
        single = dict(passed=True, cpu_seconds=1, peak_rss_bytes=1024, lanes=[lane])
        base = dict(kind="baseline", passed=True, platform="Linux-x86_64", ffmpeg=VERSION,
                    source=dict(seconds=92), timeout_s=300, reserve_mib=512, lanes=1,
                    runs={"1": single, "2": {"passed": False}})
        self.save("baseline", base)
        self.save("review", dict(authorized_target_run=True, picture_and_audio_checked=True,
                                 limits_and_resume_reviewed=True))
        self.assertFalse(evaluate(self.folder)["phase1_ready"])
        base["runs"]["retest"] = single
        self.save("baseline", base)
        self.assertTrue(evaluate(self.folder)["phase1_ready"])
        lane["speed"] = 0.8
        self.save("baseline", base)
        self.assertFalse(evaluate(self.folder)["phase1_ready"])
        self.save("media-vvc", {})
        self.assertFalse(evaluate(self.folder)["checks"]["compatibility"])
