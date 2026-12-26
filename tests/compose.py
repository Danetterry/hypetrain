"""Validate feed profiles without a Docker daemon or project secrets."""
import json
import os
import re
import shlex
import subprocess
from pathlib import Path

compose = shlex.split(os.getenv("COMPOSE_CMD", "docker compose"))
env = dict(PATH=os.environ["PATH"], POSTGRES_PASSWORD="fixture", MINIO_PASSWORD="fixture")
for profile, extra in [("", []), ("feed-direct", ["direct"]), ("feed-tor", ["tor"]),
                       ("feed-routes", ["direct", "tor"]), ("*", ["direct", "tor"])]:
    command = compose + ["--env-file", os.devnull]
    if profile:
        command.extend(["--profile", profile])
    config = subprocess.check_output(command + ["config", "--format", "json"],
                                     cwd=Path(__file__).resolve().parents[1], env=env)
    services = json.loads(config)["services"]
    for name, service in services.items():
        if "image" in service:
            assert re.search(r"@sha256:[0-9a-f]{64}$", service["image"]), name
    app = services["app"]
    for base, network, key in [("rsshub", "default", "PROXY_URI"),
                               ("rss-bridge", "bridges", "RSSBRIDGE_PROXY_URL")]:
        for mode in ["", "xray", "proxy", "tor", "direct"]:
            name = base + ("-" + mode if mode else "")
            required = mode in ("", "xray", "proxy")
            assert (name in services) == (required or mode in extra), (profile, name)
            if name not in services:
                continue
            adapter = services[name]
            assert network in app["networks"] and network in adapter["networks"]
            assert adapter["environment"][key] == "http://app:8081"
            assert adapter["healthcheck"]["test"]
            if required:
                assert app["depends_on"][name]["condition"] == "service_healthy"
    print(profile or "default", "OK")
