#!/usr/bin/env python3
"""Envía un SMS. Uso: SMSGATE_URL=... SMSGATE_KEY=... enviar.py 5512345678 "texto" """
import json
import os
import sys
import urllib.error
import urllib.request
import uuid


def send(to, content, request_id=None):
    req = urllib.request.Request(
        os.environ["SMSGATE_URL"].rstrip("/") + "/v1/messages",
        data=json.dumps({"to": to, "content": content, "request_id": request_id or str(uuid.uuid4())}).encode(),
        headers={"Authorization": "Bearer " + os.environ["SMSGATE_KEY"], "Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=10) as r:
        return json.load(r)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    try:
        print(json.dumps(send(sys.argv[1], sys.argv[2]), indent=2, ensure_ascii=False))
    except urllib.error.HTTPError as e:
        sys.exit(f"HTTP {e.code}: {e.read().decode()}")
