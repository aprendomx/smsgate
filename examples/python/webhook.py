#!/usr/bin/env python3
"""Recibe webhooks y verifica su firma. Uso: WEBHOOK_SECRET=whsec_... webhook.py [puerto]"""
import hashlib
import hmac
import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MAX_SKEW = 300  # segundos


def verify(secret, timestamp, signature, body, now=None):
    """Valida la firma sobre los bytes exactos del body."""
    try:
        fresh = abs((time.time() if now is None else now) - int(timestamp)) <= MAX_SKEW
    except (TypeError, ValueError):
        return False
    expected = "sha256=" + hmac.new(secret.encode(), timestamp.encode() + b"." + body, hashlib.sha256).hexdigest()
    return fresh and hmac.compare_digest(expected.encode(), (signature or "").encode())


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(min(int(self.headers.get("Content-Length") or 0), 1 << 20))
        h = self.headers
        if not verify(os.environ["WEBHOOK_SECRET"], h.get("X-Smsgate-Timestamp"), h.get("X-Smsgate-Signature"), body):
            self.send_response(401)
            self.end_headers()
            return
        event = json.loads(body)  # puede repetirse: deduplica por event["id"]
        print(event["type"], event["data"])
        self.send_response(204)
        self.end_headers()


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 9000
    ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
