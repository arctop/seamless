#!/usr/bin/env python3
"""preview.py: serve a site-src build over the rest of docs/

    python3 site-src/preview.py                         # site-src/.out over docs/, on 127.0.0.1:8898
    python3 site-src/preview.py --out DIR --port 0      # another build, on a free port

A path the build wrote is served from the build; every other path from docs/,
so the docs, /compare/ and the scenes resolve as they will after cutover. It
binds 127.0.0.1 only, sends no-store so every reload is fresh, and serves GET
and HEAD alone. The first line it prints is the address, for scripts that
start it with --port 0. Python 3.9+, standard library only.
"""
import http.server
import os
import sys
from functools import partial

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)

TYPES = {
    ".js": "text/javascript; charset=utf-8",
    ".mjs": "text/javascript; charset=utf-8",
    ".css": "text/css; charset=utf-8",
    ".html": "text/html; charset=utf-8",
    ".json": "application/json; charset=utf-8",
    ".txt": "text/plain; charset=utf-8",
    ".md": "text/markdown; charset=utf-8",
    ".svg": "image/svg+xml",
    ".webp": "image/webp",
    ".avif": "image/avif",
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".woff2": "font/woff2",
    ".glsl": "text/plain; charset=utf-8",
}


class Overlay(http.server.SimpleHTTPRequestHandler):
    """SimpleHTTPRequestHandler over two roots: the build first, then docs/"""

    extensions_map = dict(http.server.SimpleHTTPRequestHandler.extensions_map, **TYPES)

    def __init__(self, *args, out, docs, **kwargs):
        self.roots = (out, docs)
        super().__init__(*args, directory=out, **kwargs)

    def translate_path(self, path):
        first = None
        for root in self.roots:
            self.directory = root
            candidate = super().translate_path(path)
            first = first or candidate
            if os.path.isfile(candidate):
                return candidate
            if os.path.isdir(candidate) and os.path.isfile(os.path.join(candidate, "index.html")):
                return candidate
        return first

    def end_headers(self):
        self.send_header("Cache-Control", "no-store")
        super().end_headers()

    def log_message(self, fmt, *args):
        if os.environ.get("SITE_PREVIEW_QUIET"):
            return
        super().log_message(fmt, *args)


def main(argv):
    out = os.path.join(HERE, ".out")
    docs = os.path.join(ROOT, "docs")
    port = 8898
    args = list(argv)
    while args:
        a = args.pop(0)
        if a == "--out" and args:
            out = os.path.abspath(args.pop(0))
        elif a == "--docs" and args:
            docs = os.path.abspath(args.pop(0))
        elif a == "--port" and args and args[0].isdigit():
            port = int(args.pop(0))
        else:
            print("usage: preview.py [--out DIR] [--docs DIR] [--port N]", file=sys.stderr)
            return 2
    if not os.path.isfile(os.path.join(out, "index.html")):
        print("site-preview: %s holds no build; run make site-build first" % out, file=sys.stderr)
        return 1
    handler = partial(Overlay, out=out, docs=docs)
    server = http.server.ThreadingHTTPServer(("127.0.0.1", port), handler)
    print("site-preview: http://127.0.0.1:%d/ (the build in %s over %s)" % (server.server_address[1], out, docs), flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
