#!/usr/bin/python3 -I
"""Fixed SSH command installed outside the checkout. Accept one validated request."""
import fcntl
import os
import re
import subprocess
import sys

ROOT = "/www/wwwroot/hongguo"
LIVE = "hgweb:phase1"
PREVIOUS = "hgweb:previous"
IMAGE = r"sha256:[a-f0-9]{64}"
COMPOSE = ("docker", "compose", "-p", "hgweb", "-f", "docker-compose.yaml")
GIT = ("runuser", "-u", "www", "--", "git")


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def run(*args):
    # Keep remote URLs, command output and host details out of public logs.
    result = subprocess.run(args, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                            stderr=subprocess.DEVNULL, text=True, cwd=ROOT)
    require(result.returncode == 0, "Failed: " + " ".join(args[:2]))
    return result.stdout.strip()


def git(*args):
    return run(*GIT, *args)


def current():
    cid = run(*COMPOSE, "ps", "--all", "-q", "api")
    require(re.fullmatch("[a-f0-9]{12,64}", cid), "Expected a single API container")
    image = run("docker", "inspect", "-f", "{{.Image}}", cid)
    require(re.fullmatch(IMAGE, image), "Invalid image ID")
    return image


def smoke(online=False):
    run(*COMPOSE, "exec", "-T", "api", "python3", "/tools/api-smoke.py",
        *(["--online"] if online else []))


def activate(image, online=False):
    run("docker", "image", "tag", image, LIVE)
    run(*COMPOSE, "up", "-d", "--force-recreate", "--no-build", "--pull", "never",
        "--wait", "--wait-timeout", "90", "api")
    require(current() == image, "Unexpected running image")
    smoke(online)


def check_target(target):
    upstream = git("ls-remote", "origin", "refs/heads/main").split()
    require(upstream == [target, "refs/heads/main"], "main advanced, rerun on latest main")


def release(line):
    match = re.fullmatch(r"(preflight|deploy|rollback) ([a-f0-9]{40}) (-|" + IMAGE + ")", line)
    require(match, "Invalid operation, revision or image")
    action, target, requested = match.groups()
    require((action == "rollback") == (requested != "-"), "Invalid rollback confirmation")
    require(git("branch", "--show-current") == "main", "Unexpected branch")
    require(not git("status", "--porcelain"), "Dirty checkout")
    require(re.fullmatch(r"(https://github.com/|git@github.com:)bitwaters/hongguoweb(\.git)?",
                         git("remote", "get-url", "origin")), "Unexpected origin")
    run(*COMPOSE, "config", "--quiet")
    old = current()
    print("Current image", old, flush=True)
    if action == "rollback":
        require(run("docker", "image", "inspect", "-f", "{{.Id}}", PREVIOUS) == requested,
                "Previous image changed")
        require(requested != old, "Already running this image")
        candidate = requested
    else:
        if action == "preflight":
            print("Checkout", git("rev-parse", "HEAD"))
            print("Previous image", run("docker", "image", "ls", "--no-trunc",
                                        "--format", "{{.ID}}", PREVIOUS) or "none", flush=True)
        smoke()
        check_target(target)
        if action == "preflight":
            return
        git("fetch", "--no-tags", "origin", "main")
        require(git("rev-parse", "FETCH_HEAD") == target, "Unexpected fetched SHA")
        git("merge-base", "--is-ancestor", "HEAD", target)
        git("diff", "--exit-code", "HEAD", target, "--", "docker-compose.yaml",
            "internal/store/schema.sql", "internal/store/store.go", "scripts/deploy/gate.py")
        git("merge", "--ff-only", target)
        require(git("rev-parse", "HEAD") == target and not git("status", "--porcelain"),
                "Checkout verification failed")
        run(*COMPOSE, "build", "api")
        candidate = run("docker", "image", "inspect", "-f", "{{.Id}}", LIVE)
        require(re.fullmatch(IMAGE, candidate), "Build produced no image")
        # A second merge may have landed during a long image build.
        check_target(target)
        require(current() == old, "Running version changed during build")
        if candidate == old:
            smoke(online=True)
            print("Image unchanged, checks passed")
            return
    # Keep the original image reachable even during replacement.
    run("docker", "image", "tag", old, "hgweb:rescue")
    try:
        activate(candidate, online=(action == "deploy"))
    except Exception:
        print("Activation failed, restoring original image", flush=True)
        activate(old)
        raise RuntimeError("Original image restored and verified")
    run("docker", "image", "tag", old, PREVIOUS)
    print("Active image", candidate, "previous image", old, flush=True)


if __name__ == "__main__":
    os.environ.clear()
    os.environ.update(PATH="/usr/sbin:/usr/bin:/sbin:/bin", HOME="/root", LANG="C.UTF-8")
    try:
        with open("/run/lock/hgweb-release.lock", "a", encoding="ascii") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            release(sys.stdin.readline(180).rstrip("\n"))
    except (OSError, RuntimeError) as error:
        sys.exit(str(error))
