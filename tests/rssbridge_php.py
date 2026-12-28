"""Exercise the actual PHP request path (including TLS) against loopback only.

Default: build the Compose adapter and run it without an external network.
Without Docker: --native /path/to/already-patched/pinned/rss-bridge, plus
COMPOSE_CMD and PHP_BIN if needed. Never treat native mode as a container test.
"""
import argparse
import json
import os
from pathlib import Path
import shlex
import subprocess
import tempfile

root = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--native", type=Path, metavar="PATCHED_RSSBRIDGE")
args = parser.parse_args()
compose = shlex.split(os.getenv("COMPOSE_CMD", "docker compose")) + ["--env-file", os.devnull]
# Parse/build without using local project passwords or any source credentials.
env = {k: v for k, v in os.environ.items() if k in
       {"PATH", "HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG",
        "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "BUILDKIT_HOST", "TMPDIR"}}
env.update(POSTGRES_PASSWORD="fixture", MINIO_PASSWORD="fixture")
spec = json.loads(subprocess.check_output(compose + ["config", "--format", "json"], cwd=root, env=env))
service = spec["services"]["rss-bridge"]
timeout = str(service["environment"]["RSSBRIDGE_HTTP_TIMEOUT"])
assert timeout == "20"
fixture = root / "tests/rssbridge_http_fixture.php"
with tempfile.TemporaryDirectory() as tmp:
    temp = Path(tmp)
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                    "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1",
                    "-days", "1", "-keyout", str(temp / "key.pem"), "-out", str(temp / "cert.pem")],
                   check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if args.native:
        print("Mode: native pinned PHP source (not an image test)", flush=True)
        runtime = {k: v for k, v in os.environ.items() if k in
                   {"PATH", "HOME", "PHPRC", "PHP_INI_SCAN_DIR", "LD_LIBRARY_PATH", "SYSTEMROOT"}}
        subprocess.run([os.getenv("PHP_BIN", "php"), str(fixture), "test", tmp], check=True, timeout=75,
                       env={**runtime, "RSSBRIDGE_HTTP_TIMEOUT": timeout, "RSSBRIDGE_TEST_SOURCE": str(args.native.resolve())})
    else:
        print("Mode: built Compose RSS-Bridge image, loopback only", flush=True)
        subprocess.run(compose + ["build", "rss-bridge"], check=True, cwd=root, env=env)
        # Run as the fixture owner so the ephemeral private key stays 0600.
        subprocess.run(["docker", "run", "--rm", "--network", "none",
                        "--user", f"{os.getuid()}:{os.getgid()}",
                        "-v", f"{temp}:/fixture-certs:ro", "-v", f"{fixture}:/fixture.php:ro",
                        "-e", f"RSSBRIDGE_HTTP_TIMEOUT={timeout}", "--entrypoint", "php",
                        service["image"], "/fixture.php", "test", "/fixture-certs"],
                       check=True, timeout=75, cwd=root, env=env)
