"""Local TLS/CONNECT timing regression. No requests to public hosts."""
import os
import socket
import ssl
import subprocess
import tempfile
import threading
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PATCH = ROOT / "rss-bridge/set-connect-timeout.sh"
OLD = '        curl_setopt($ch, CURLOPT_CONNECTTIMEOUT, 1);'
NEW = '        curl_setopt($ch, CURLOPT_CONNECTTIMEOUT, 12);'

with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    src = root / "http.php"
    original = Path(os.environ["RSSBRIDGE_HTTP_SOURCE"]).read_text() if "RSSBRIDGE_HTTP_SOURCE" in os.environ else "<?php\n" + OLD + "\n"
    assert original.count(OLD) == 1
    src.write_text(original)
    subprocess.run(["sh", str(PATCH), str(src)], check=True)
    assert src.read_text() == original.replace(OLD, NEW)
    for unexpected in (original.replace(OLD, ""), original + "\n" + OLD, original + "\n" + NEW, src.read_text()):
        src.write_text(unexpected)
        assert subprocess.run(["sh", str(PATCH), str(src)], capture_output=True).returncode != 0
        assert src.read_text() == unexpected
    print("Pinned patch: exact single change, absent/duplicate/already-patched inputs rejected")

    cert, key = root / "cert.pem", root / "key.pem"
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                    "-subj", "/CN=feed.fixture.invalid", "-addext", "subjectAltName=DNS:feed.fixture.invalid",
                    "-days", "1", "-keyout", str(key), "-out", str(cert)],
                   check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain(cert, key)

    def attempt(connect, total):
        server = socket.socket()
        server.bind(("127.0.0.1", 0))
        server.listen()
        server.settimeout(5)
        port = server.getsockname()[1]
        out = []
        def serve():
            try:
                conn, _ = server.accept()
                with conn:
                    conn.settimeout(5)
                    data = b""
                    while b"\r\n\r\n" not in data:
                        chunk = conn.recv(1024)
                        if not chunk:
                            return
                        data += chunk
                    assert data.startswith(b"CONNECT feed.fixture.invalid:443 HTTP/")
                    # The local proxy takes 1.6 seconds to finish CONNECT.
                    time.sleep(1.6)
                    conn.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
                    with tls.wrap_socket(conn, server_side=True) as secure:
                        data = secure.recv(4096)
                        if not data:
                            return
                        assert b"GET /feed HTTP/" in data
                        body = b"<rss version='2.0'><channel><title>Fixture</title></channel></rss>"
                        secure.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: application/rss+xml\r\nContent-Length: " + str(len(body)).encode() + b"\r\nConnection: close\r\n\r\n" + body)
            except OSError as e:
                out.append(e)
            finally:
                server.close()
        th = threading.Thread(target=serve)
        th.start()
        start = time.monotonic()
        result = subprocess.run(["curl", "--silent", "--show-error", "--noproxy", "",
                                 "--proxy", f"http://127.0.0.1:{port}", "--cacert", str(cert),
                                 "--connect-timeout", str(connect), "--max-time", str(total),
                                 "https://feed.fixture.invalid/feed"], capture_output=True)
        elapsed = time.monotonic() - start
        th.join(6)
        assert not th.is_alive()
        print(f"connect={connect}s total={total}s: curl exit {result.returncode}, {elapsed:.2f}s")
        return result

    before = attempt(1, 3)
    after = attempt(12, 20)
    assert before.returncode == 28
    assert after.returncode == 0 and b"<title>Fixture</title>" in after.stdout

print("Slow CONNECT reproduced and recovered with trusted local TLS; no external traffic")
