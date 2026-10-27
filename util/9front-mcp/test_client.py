#!/usr/bin/env python3
"""Minimal MCP stdio client for exercising util/9front-mcp/server.py."""
import json
import subprocess
import sys
import os

SERVER = os.path.join(os.path.dirname(os.path.abspath(__file__)), "server.py")


class MCP:
    def __init__(self, env=None):
        self.p = subprocess.Popen(
            [sys.executable, SERVER],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE,
            stderr=subprocess.PIPE, text=True, bufsize=1,
            env={**os.environ, **(env or {})},
        )
        self.n = 0

    def _send(self, method, params=None, notify=False):
        msg = {"jsonrpc": "2.0", "method": method}
        if params is not None:
            msg["params"] = params
        if not notify:
            self.n += 1
            msg["id"] = self.n
        self.p.stdin.write(json.dumps(msg) + "\n")
        self.p.stdin.flush()
        if notify:
            return None
        while True:
            line = self.p.stdout.readline()
            if not line:
                err = self.p.stderr.read()
                raise RuntimeError("server died: " + err)
            resp = json.loads(line)
            if resp.get("id") == self.n:
                return resp

    def init(self):
        r = self._send("initialize", {
            "protocolVersion": "2025-06-18",
            "capabilities": {},
            "clientInfo": {"name": "test", "version": "0"},
        })
        self._send("notifications/initialized", None, notify=True)
        return r

    def tools(self):
        return self._send("tools/list")

    def call(self, name, **args):
        return self._send("tools/call", {"name": name, "arguments": args})

    def close(self):
        try:
            self.p.stdin.close()
        except OSError:
            pass
        self.p.wait(timeout=5)


def content(resp):
    """Return text parts or the image as (mime, base64)."""
    result = resp.get("result") or {}
    if "error" in resp:
        raise RuntimeError(resp["error"])
    out = []
    for c in result.get("content", []):
        if c.get("type") == "text":
            out.append(c["text"])
        elif c.get("type") == "image":
            out.append("<image %s %d bytes>" % (c["mimeType"], len(c["data"])))
    return "\n".join(out) if out else result


if __name__ == "__main__":
    m = MCP()
    print("init:", m.init()["result"]["serverInfo"])
    names = [t["name"] for t in m.tools()["result"]["tools"]]
    print("tools:", " ".join(names))
    for cmd in sys.argv[1:]:
        print("\n>>>", cmd)
        print(content(m.call("vm_console", cmd=cmd, timeout=60)))
    m.close()
