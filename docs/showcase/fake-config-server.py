#!/usr/bin/env python3
"""Tiny stand-in for the config server, for the showcase and offline tests.

Speaks the one endpoint envmgr uses: GET /config/{app}/{env}?format=env
with the X-Api-Key header. Usage: fake-config-server.py [port]
"""
import http.server, sys

KEY = "cfs_demo_readonly"
BODY = (b"PAYMENTS__URL=https://payments.dev.example.com\n"
        b"DB__HOST=db.dev.example.com\nDB__PORT=5432\n"
        b'FEATURE_FLAGS="beta,new-checkout"\n')

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.headers.get("X-Api-Key") != KEY:
            self.send_response(403); self.end_headers()
            self.wfile.write(b'{"error":"forbidden"}'); return
        if self.path == "/config/billing-service/dev?format=env":
            self.send_response(200)
            self.send_header("Content-Type", "text/plain"); self.end_headers()
            self.wfile.write(BODY)
        else:
            self.send_response(404); self.end_headers()
    def log_message(self, *a): pass

port = int(sys.argv[1]) if len(sys.argv) > 1 else 5099
http.server.HTTPServer(("127.0.0.1", port), Handler).serve_forever()
