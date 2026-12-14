#!/usr/bin/env python3
"""A stand-in for the GitHub releases API, for update-rehearsal.sh.

It serves one release from a directory, reading the directory on every
request, so a rehearsal swaps the release by rewriting two files:

    DIR/tag      the release tag (vX.Y.Z)
    DIR/binary   the release asset, served as hangar_<tag>_linux_<arch>

    GET /repos/<repo>/releases/latest    tag_name and two assets, with an ETag
    GET /repos/<repo>/releases/assets/1  the binary (Accept: application/octet-stream)
    GET /repos/<repo>/releases/assets/2  sha256sums

Every request is logged to stderr. Nothing here is GitHub: no tokens, no
other routes. Bind it to loopback only; the updater accepts a plaintext
origin there and nowhere else.

    update-rehearsal-api.py --dir /tmp/rel --addr 127.0.0.1:8787 --repo imluckii/hangar
    update-rehearsal-api.py --selftest          # serve, ask, verify, exit 0

The selftest is the script's own proof that it speaks the wire the updater
reads; run it before a rehearsal on a machine you do not trust to have done
so before.
"""

import argparse
import hashlib
import json
import platform
import sys
import threading
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

MIN_ASSET = 1 << 20  # the updater refuses anything smaller than this


def arch() -> str:
    m = platform.machine().lower()
    return {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(m, m)


class Handler(BaseHTTPRequestHandler):
    repo = "imluckii/hangar"
    directory = Path(".")
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):  # one line per request, on stderr
        sys.stderr.write("api  %s\n" % (fmt % args))
        sys.stderr.flush()

    def _read(self, name: str) -> bytes:
        return (self.directory / name).read_bytes()

    def _send(self, status: int, body: bytes, content_type: str, etag: str | None = None) -> None:
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        if etag:
            self.send_header("ETag", etag)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        base = f"/repos/{self.repo}/releases"
        try:
            if self.path == f"{base}/latest":
                tag = (self.directory / "tag").read_text().strip()
                binary = self._read("binary")
                if not tag or len(binary) < MIN_ASSET:
                    return self._send(500, b"the release directory is not ready (tag, or a binary under 1 MiB)\n", "text/plain")
                origin = f"http://{self.headers.get('Host', '127.0.0.1')}"
                name = f"hangar_{tag}_linux_{arch()}"
                sums = f"{hashlib.sha256(binary).hexdigest()}  {name}\n".encode()
                etag = 'W/"' + hashlib.sha256(tag.encode() + binary).hexdigest()[:16] + '"'
                if self.headers.get("If-None-Match") == etag:
                    return self._send(304, b"", "application/json", etag)
                body = json.dumps({
                    "tag_name": tag,
                    "assets": [
                        {"name": name, "url": f"{origin}{base}/assets/1", "size": len(binary)},
                        {"name": "sha256sums", "url": f"{origin}{base}/assets/2", "size": len(sums)},
                    ],
                }).encode()
                return self._send(200, body, "application/json", etag)
            if self.path == f"{base}/assets/1":
                return self._send(200, self._read("binary"), "application/octet-stream")
            if self.path == f"{base}/assets/2":
                tag = (self.directory / "tag").read_text().strip()
                binary = self._read("binary")
                sums = f"{hashlib.sha256(binary).hexdigest()}  hangar_{tag}_linux_{arch()}\n"
                return self._send(200, sums.encode(), "application/octet-stream")
            return self._send(404, b'{"message":"no route"}', "application/json")
        except OSError as err:
            return self._send(500, f"{err}\n".encode(), "text/plain")


def serve(directory: Path, addr: str, repo: str) -> ThreadingHTTPServer:
    Handler.directory = directory
    Handler.repo = repo
    server = ThreadingHTTPServer(("127.0.0.1", int(addr.split(":")[1])), Handler)
    server.daemon_threads = True
    return server


def selftest(tmp: Path) -> int:
    data = (b"#!/bin/sh\n# " + b"x" * (MIN_ASSET + 16) + b"\necho 'hangar v9.9.9 (commit x, built y)'\n")
    (tmp / "binary").write_bytes(data)
    (tmp / "tag").write_text("v9.9.9\n")
    server = serve(tmp, "127.0.0.1:0", "imluckii/hangar")
    threading.Thread(target=server.serve_forever, daemon=True).start()
    url = f"http://127.0.0.1:{server.server_address[1]}/repos/imluckii/hangar/releases"
    failures = []
    try:
        with urllib.request.urlopen(url + "/latest") as r:
            latest = json.load(r)
            etag = r.headers.get("ETag")
        want_name = f"hangar_v9.9.9_linux_{arch()}"
        if latest.get("tag_name") != "v9.9.9" or [a["name"] for a in latest["assets"]] != [want_name, "sha256sums"]:
            failures.append(f"latest.json is not what the updater looks for: {latest}")
        req = urllib.request.Request(url + "/latest", headers={"If-None-Match": etag or ""})
        try:
            urllib.request.urlopen(req)
            failures.append("a matching If-None-Match did not answer 304")
        except urllib.error.HTTPError as err:
            if err.code != 304:
                failures.append(f"conditional read answered {err.code}, want 304")
        with urllib.request.urlopen(url + "/assets/1") as r:
            asset = r.read()
        with urllib.request.urlopen(url + "/assets/2") as r:
            sums = r.read().decode()
        if asset != data:
            failures.append("asset 1 is not the binary")
        want_sums = f"{hashlib.sha256(data).hexdigest()}  {want_name}\n"
        if sums != want_sums:
            failures.append(f"sha256sums is {sums!r}, want {want_sums!r}")
    except Exception as err:  # the selftest reports, it does not raise
        failures.append(f"{type(err).__name__}: {err}")
    finally:
        server.shutdown()
        server.server_close()
    if failures:
        for f in failures:
            print("FAIL " + f)
        return 1
    print("update-rehearsal-api: selftest ok (latest, 304 on a matching validator, asset, sha256sums)")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description="A stand-in for the GitHub releases API (loopback only).")
    ap.add_argument("--dir", type=Path, help="directory holding `tag` and `binary`; read on every request")
    ap.add_argument("--addr", default="127.0.0.1:8787", help="host:port to listen on (loopback only)")
    ap.add_argument("--repo", default="imluckii/hangar", help="the repository path to answer under")
    ap.add_argument("--selftest", action="store_true", help="serve on a free port, ask, verify, exit")
    args = ap.parse_args()
    if args.selftest:
        import tempfile

        with tempfile.TemporaryDirectory(prefix="hangar-rehearsal-api-") as d:
            return selftest(Path(d))
    if not args.dir:
        ap.error("--dir is required")
    host = args.addr.split(":")[0]
    if host not in ("127.0.0.1", "localhost", "::1"):
        ap.error("this stand-in binds to loopback only")
    server = serve(args.dir, args.addr, args.repo.strip("/"))
    print(f"update-rehearsal-api: serving {args.dir} as {args.repo} on http://{args.addr}", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
