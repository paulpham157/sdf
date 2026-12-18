#!/usr/bin/env python3
"""Loopback Chat Completions stand-in for the sdf-recall drive.

Binds 127.0.0.1 on a free port, writes that port to argv[1], and appends
redacted POST lines to argv[2]. The judge key is VERIFY_JUDGE_KEY in the
environment. The log never stores that value.
"""

import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

portfile = sys.argv[1]
reqlog = sys.argv[2]
key = os.environ.get("VERIFY_JUDGE_KEY", "")
verdict = (
    '{"decision_matches":[{"label_id":"stay-on-sqlite","recorded_id":"stay-sqlite",'
    '"relation":"paraphrase","reason":"Both keep the collector store on SQLite."}],'
    '"link_matches":[],"classification":{"kind":"reject","label":"rejection_recorded",'
    '"reason":"The stored decision records the alternative the label kept."}}'
)


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"ok"
        self.send_response(200)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0") or "0")
        raw = self.rfile.read(length) if length else b""
        auth = self.headers.get("Authorization", "")
        matched = key != "" and auth == "Bearer " + key
        model = ""
        try:
            model = json.loads(raw).get("model", "")
        except json.JSONDecodeError:
            model = ""
        with open(reqlog, "a", encoding="utf-8") as fh:
            fh.write(
                "POST %s model=%s authorization=%s\n"
                % (self.path, model, "Bearer <REDACTED>" if matched else "mismatch")
            )
        if not matched or self.path != "/v1/chat/completions":
            self.send_response(401 if not matched else 404)
            self.end_headers()
            return
        payload = json.dumps(
            {"choices": [{"message": {"content": verdict}}]}
        ).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, fmt, *args):
        return


server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(portfile, "w", encoding="utf-8") as fh:
    fh.write(str(server.server_address[1]))
server.serve_forever()
