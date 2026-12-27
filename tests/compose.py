"""Validate feed profiles without a Docker daemon or project secrets."""
import json
import os
import re
import shlex
import subprocess
from pathlib import Path

compose = shlex.split(os.getenv("COMPOSE_CMD", "docker compose"))
env = dict(PATH=os.environ["PATH"], POSTGRES_PASSWORD="fixture", MINIO_PASSWORD="fixture")
root = Path(__file__).resolve().parents[1]


def config(profile="", **overrides):
    command = compose + ["--env-file", os.devnull]
    if profile:
        command.extend(["--profile", profile])
    output = subprocess.check_output(command + ["config", "--format", "json"],
                                     cwd=root, env={**env, **overrides})
    return json.loads(output)["services"]


# feed-proxy used to be required. Existing invocations must still work.
for profile, extra in [("", []), ("feed-proxy", []), ("feed-direct", ["direct"]),
                       ("feed-tor", ["tor"]), ("feed-routes", ["direct", "tor"]),
                       ("*", ["direct", "tor"])]:
    services = config(profile)
    for name, service in services.items():
        if "image" in service and not name.startswith("rss-bridge"):
            assert re.search(r"@sha256:[0-9a-f]{64}$", service["image"]), name
            assert ":latest" not in service["image"], name
    assert "-pg17@" in services["postgres"]["image"]
    assert services["minio"]["image"].startswith("cgr.dev/chainguard/minio@")
    for service, volume, target in [("postgres", "pg", "/var/lib/postgresql/data"),
                                    ("minio", "minio", "/data")]:
        assert any(v["source"] == volume and v["target"] == target
                   for v in services[service]["volumes"]), service
    app = services["app"]
    assert app["environment"]["ADAPTER_PROXY"] == "1"
    assert app["environment"]["XRAY_ADDRESS"] == "xray:1080"
    assert "xray-client" in app["networks"] and "xray-client" in services["xray"]["networks"]
    for base, network, key in [("rsshub", "default", "PROXY_URI"),
                               ("rss-bridge", "bridges", "RSSBRIDGE_PROXY_URL")]:
        for mode in ["", "xray", "proxy", "tor", "direct"]:
            name = base + ("-" + mode if mode else "")
            required = mode in ("", "xray", "proxy")
            assert (name in services) == (required or mode in extra), (profile, name)
            if name not in services:
                continue
            adapter = services[name]
            assert adapter["image"] == services[base]["image"]
            assert network in app["networks"] and network in adapter["networks"]
            assert adapter["environment"][key] == "http://app:8081"
            assert adapter["healthcheck"]["test"]
            if name.startswith("rsshub"):
                assert adapter["environment"]["ALLOW_USER_SUPPLY_UNSAFE_DOMAIN"] == "false"
            if name.startswith("rss-bridge"):
                assert adapter["image"] == "hypetrain-rss-bridge:8ab9d8b-connect12"
                assert adapter["pull_policy"] == "build"
                assert Path(adapter["build"]["context"]).name == "rss-bridge"
                assert adapter["environment"]["RSSBRIDGE_HTTP_TIMEOUT"] == "20"
                assert "GET /?action=health" in " ".join(adapter["healthcheck"]["test"])
            if required:
                assert app["depends_on"][name]["condition"] == "service_healthy"
    print(profile or "default", "OK")

# An explicit per-feed route must not inherit disabled or custom global proxies.
for override in ["", "http://fixture.invalid:3128"]:
    services = config("*", RSSHUB_PROXY=override, RSSBRIDGE_PROXY=override,
                      XRAY_ADDRESS="external.invalid:1080")
    assert services["app"]["environment"]["XRAY_ADDRESS"] == "external.invalid:1080"
    for base, key in [("rsshub", "PROXY_URI"), ("rss-bridge", "RSSBRIDGE_PROXY_URL")]:
        assert services[base]["environment"][key] == override
        for mode in ["xray", "proxy", "tor", "direct"]:
            assert services[base + "-" + mode]["environment"][key] == "http://app:8081"
print("global overrides OK")

for overrides in [{}, {"REDDIT_APP_ID": "fixture-id", "REDDIT_APP_SECRET": "fixture-secret"}]:
    for name, service in config("*", **overrides).items():
        service_env = service.get("environment", {})
        for key in ("APP_ID", "APP_SECRET"):
            target = "RSSBRIDGE_REDDITBRIDGE_" + key
            if name.startswith("rss-bridge"):
                assert service_env[target] == overrides.get("REDDIT_" + key, "")
                assert service_env["RSSBRIDGE_PROXY_BY_BRIDGE"] == "false"
            else:
                assert target not in service_env and "REDDIT_" + key not in service_env
print("optional Reddit OAuth OK")

# API credentials are only sent to their corresponding app/container.
overrides = {"REDDIT_API_APPROVED":"1", "REDDIT_API_CLIENT_ID":"fixture-id", "REDDIT_API_CLIENT_SECRET":"fixture-secret", "REDDIT_API_USER_AGENT":"fixture/1.0",
             "TWITTER_CONSUMER_KEY":"fixture-key", "TWITTER_CONSUMER_SECRET":"fixture-secret"}
for name, service in config("*", **overrides).items():
    service_env = service.get("environment", {})
    for key, val in overrides.items():
        wanted = name == "app" if key.startswith("REDDIT_API_") else name.startswith("rsshub")
        assert (service_env.get(key) == val) if wanted else key not in service_env, (name,key)
print("official API config OK")

# The derived local image must retain the exact upstream pin, not a floating tag.
assert "FROM rssbridge/rss-bridge:sha-8ab9d8b@sha256:7c100c137370b3f958007a7d5ec0827bfd4fea23260b53efa593ec47763b0a54" in (root / "rss-bridge/Dockerfile").read_text()
print("RSS-Bridge upstream pin and timeout config OK")

for value in ("", "c360879ca348079f9bcd5b23450f402bfb8f2483"):
    services = config(HYPETRAIN_GIT_SHA=value)
    assert services["app"]["build"]["args"]["HYPETRAIN_GIT_SHA"] == (value or "unknown")
assert ".git" in (root / ".dockerignore").read_text().splitlines()
assert 'export HYPETRAIN_GIT_SHA="$REVISION"' in (root / ".forgejo/workflows/deploy.yml").read_text()
print("Build revision propagation OK")
