import unittest
from unittest.mock import patch
import gate

SHA = "a" * 40
OLD, NEW = ["sha256:" + c * 64 for c in "12"]


class GateTest(unittest.TestCase):
    def setUp(self):
        self.commands = []
        self.live = OLD
        self.tagged = NEW
        self.dirty = False
        self.online_failure = False
        self.remote = SHA
        self.incompatible = False
        runner = patch.object(gate, "run", self.run_command)
        runner.start()
        self.addCleanup(runner.stop)

    def run_command(self, *args):
        self.commands.append(args)
        if args[:len(gate.GIT)] == gate.GIT:
            cmd = args[len(gate.GIT)]
            if cmd == "diff" and self.incompatible:
                raise RuntimeError("incompatible")
            return {"branch": "main", "status": "dirty" if self.dirty else "",
                    "remote": "https://github.com/bitwaters/hongguoweb.git",
                    "ls-remote": self.remote + "\trefs/heads/main", "rev-parse": SHA}.get(cmd, "")
        if args[:2] == ("docker", "inspect"):
            return self.live
        if args[:3] == ("docker", "image", "inspect"):
            return NEW
        if args[:3] == ("docker", "image", "tag") and args[-1] == gate.LIVE:
            self.tagged = args[-2]
        if "ps" in args:
            return "a" * 12
        if "up" in args:
            self.live = self.tagged
        if "--online" in args and self.online_failure:
            raise RuntimeError("online")
        return ""

    def test_preflight_is_read_only(self):
        gate.release("preflight " + SHA + " -")
        for cmd in self.commands:
            self.assertFalse(set(cmd) & {"up", "build", "merge", "fetch", "tag"})

    def test_refuse_unsafe_deploy(self):
        for attr, val in (("dirty", True), ("remote", "b"*40), ("incompatible", True)):
            with patch.object(self, attr, val), self.assertRaises(RuntimeError):
                gate.release("deploy " + SHA + " -")
        self.assertFalse(any("up" in cmd or "merge" in cmd for cmd in self.commands))

    def test_bad_request(self):
        for request in ("deploy HEAD -", "deploy " + SHA + " -;id", "rollback " + SHA + " -"):
            with self.assertRaises(RuntimeError):
                gate.release(request)
        self.assertEqual(self.commands, [])

    def test_main_moves_during_build(self):
        def advance(*args):
            if "build" in args:
                self.remote = "c" * 40
            return self.run_command(*args)
        with patch.object(gate, "run", advance), self.assertRaisesRegex(RuntimeError, "advanced"):
            gate.release("deploy " + SHA + " -")
        self.assertFalse(any("up" in cmd for cmd in self.commands))

    def test_success(self):
        gate.release("deploy " + SHA + " -")
        self.assertEqual(self.live, NEW)
        self.assertIn(("docker", "image", "tag", OLD, gate.PREVIOUS), self.commands)
        self.assertTrue(any("--online" in cmd for cmd in self.commands))

    def test_failed_release_restores_image_and_fails_job(self):
        self.online_failure = True
        with self.assertRaisesRegex(RuntimeError, "restored"):
            gate.release("deploy " + SHA + " -")
        self.assertEqual(self.live, OLD)
        self.assertEqual(sum("up" in cmd for cmd in self.commands), 2)
        self.assertFalse(any("down" in cmd or "--volumes" in cmd for cmd in self.commands))

    def test_explicit_rollback(self):
        with self.assertRaisesRegex(RuntimeError, "changed"):
            gate.release("rollback " + SHA + " " + OLD)
        gate.release("rollback " + SHA + " " + NEW)
        self.assertEqual(self.live, NEW)
        self.assertFalse(any("build" in c or "merge" in c for c in self.commands))
