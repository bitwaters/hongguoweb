"""Run the API with a throwaway database. Never accept another service on port 8080."""
import os
import socket
import subprocess
import sys
import tempfile
import time

with tempfile.TemporaryDirectory(prefix="hgweb-test-") as root:
    address = ("127.0.0.1", 8080)
    with socket.socket() as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind(address)
    env = dict(os.environ, DATA_DIR=root + "/data", CACHE_DIR=root + "/cache")
    os.mkdir(env["DATA_DIR"], 0o700)
    os.mkdir(env["CACHE_DIR"], 0o700)
    process = subprocess.Popen(["./bin/hgweb", "serve"], env=env)
    try:
        deadline = time.monotonic() + 20
        while process.poll() is None:
            try:
                with socket.create_connection(address, timeout=1):
                    break
            except OSError:
                if time.monotonic() > deadline:
                    raise TimeoutError("API startup timed out")
                time.sleep(0.2)
        if process.poll() is not None:
            sys.exit("API exited before smoke test")
        subprocess.run([sys.executable, "scripts/api-smoke.py"], check=True, env=env)
    finally:
        if process.poll() is None:
            process.terminate()
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
    if process.returncode != 0:
        sys.exit("API shutdown failed")
