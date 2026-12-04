#!/usr/bin/env python3
"""Llama a una herramienta del servidor MCP por stdio y enseña la respuesta.

Sirve para las herramientas que todavia no estan conectadas a un cliente, o
para limpiar artefactos (por ejemplo los handoffs que dejo una prueba de
humo) sin abrir un cliente de verdad.

Uso:
  python scripts/mcp-call.py delete-handoff --args '{"path": "C:\\\\tmp\\\\p", "handoffId": "x"}'
  python scripts/mcp-call.py vault-stats
  python scripts/mcp-call.py --list
"""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from pathlib import Path

DEFAULT_BINARY = r"C:\MCPs\clone\mcp-go-context\bin\mcp-context-server.exe"
DEFAULT_CONFIG = str(Path.home() / ".mcp-go-context" / "config.json")


class MCP:
    def __init__(self, binary: str, config: str):
        self.proc = subprocess.Popen(
            [binary, "--transport", "stdio", "--config", config],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            text=True,
            encoding="utf-8",
            bufsize=1,
        )
        self.counter = 0

    def request(self, method: str, params: dict | None = None) -> dict:
        self.counter += 1
        message = {"jsonrpc": "2.0", "id": self.counter, "method": method}
        if params is not None:
            message["params"] = params
        assert self.proc.stdin is not None
        self.proc.stdin.write(json.dumps(message) + "\n")
        self.proc.stdin.flush()
        assert self.proc.stdout is not None
        line = self.proc.stdout.readline()
        if not line:
            raise RuntimeError("the server closed the connection")
        return json.loads(line)

    def call(self, name: str, arguments: dict) -> str:
        response = self.request("tools/call", {"name": name, "arguments": arguments})
        if "error" in response:
            return f"ERROR: {response['error'].get('message')}"
        content = response.get("result", {}).get("content", [])
        return "\n".join(item.get("text", "") for item in content if item.get("type") == "text")

    def close(self) -> None:
        try:
            if self.proc.stdin:
                self.proc.stdin.close()
            self.proc.wait(timeout=5)
        except Exception:
            self.proc.kill()


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("tool", nargs="?", help="name of the tool to call")
    parser.add_argument("--args", default="{}", help="arguments of the tool as JSON")
    parser.add_argument("--binary", default=DEFAULT_BINARY)
    parser.add_argument("--config", default=DEFAULT_CONFIG)
    parser.add_argument("--list", action="store_true", help="only list the tools")
    args = parser.parse_args()

    client = MCP(args.binary, args.config)
    try:
        client.request("initialize", {"protocolVersion": "2025-11-25", "capabilities": {}})
        if args.list or not args.tool:
            names = sorted(t["name"] for t in client.request("tools/list").get("result", {}).get("tools", []))
            print("\n".join(names))
            return 0
        try:
            arguments = json.loads(args.args)
        except json.JSONDecodeError as err:
            print(f"ERROR: invalid JSON in --args: {err}")
            return 2
        output = client.call(args.tool, arguments)
        print(output)
        return 1 if output.startswith("ERROR") else 0
    finally:
        client.close()


if __name__ == "__main__":
    raise SystemExit(main())