#!/usr/bin/env python3
"""Prueba de humo del servidor MCP: arranca el binario, lista las herramientas
y ejecuta una llamada real de cada familia (memoria, bóveda, continuidad).

Uso:
  python scripts/mcp-smoke.py [--binary RUTA] [--config RUTA]
"""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
import time
from pathlib import Path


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
    parser.add_argument("--binary", default=r"C:\MCPs\clone\mcp-go-context\bin\mcp-context-server.exe")
    parser.add_argument("--config", default=str(Path.home() / ".mcp-go-context" / "config.json"))
    parser.add_argument("--path", default=str(Path.cwd()))
    args = parser.parse_args()

    client = MCP(args.binary, args.config)
    failures = 0
    try:
        init = client.request("initialize", {"protocolVersion": "2025-11-25", "capabilities": {}})
        print("initialize:", init.get("result", {}).get("serverInfo", {}))

        tools = client.request("tools/list").get("result", {}).get("tools", [])
        names = sorted(t["name"] for t in tools)
        print(f"tools/list: {len(names)} tools")
        print("  " + ", ".join(names))

        required = [
            "resume-context", "save-handoff", "delete-handoff", "vault-search", "vault-read", "vault-write",
            "vault-list", "vault-stats", "vault-sync", "import-claude-code",
            "import-claude-desktop", "import-minimax", "import-all",
            "memory-stats", "promote-memory", "suggest-promotions",
        ]
        missing = [name for name in required if name not in names]
        if missing:
            print("MISSING TOOLS: " + ", ".join(missing))
            failures += 1

        # El identificador del handoff de la prueba: se borra al final, para no
        # dejar residuos en el store de continuidad ni en la bóveda.
        smoke_handoff = f"smoke-test-{int(time.time())}"

        checks = [
            ("vault-search", {"query": "teowin", "limit": 3}, "vault-search"),
            ("vault-stats", {}, "vault-stats"),
            ("resume-context", {"path": args.path, "depth": "wake"}, "resume-context"),
            ("memory-stats", {}, "memory-stats"),
            ("remember-conversation", {
                "key": "smoke-test-memoria",
                "content": "Prueba de humo: la memoria se escribe a la vez en el JSON y en la bóveda.",
                "tags": ["smoke"],
                "path": args.path,
            }, "remember-conversation"),
            ("save-handoff", {
                "path": args.path,
                "handoffId": smoke_handoff,
                "objective": "Prueba de humo del handoff",
                "nextStep": "Verificar la nota de handoff en la bóveda",
                "pending": ["comprobar la nota"],
                "sourceClient": "minimax",
            }, "save-handoff"),
            ("vault-list", {"type": "handoff", "limit": 3}, "vault-list"),
        ]

        for name, arguments, label in checks:
            output = client.call(name, arguments)
            first = output.splitlines()[0] if output else "(sin salida)"
            status = "OK " if output and not output.startswith("ERROR") else "ERR"
            if status == "ERR":
                failures += 1
            print(f"{status} {label}: {first[:110]}")

        # La nota de la memoria debe existir en la bóveda.
        read = client.call("vault-read", {"path": "10-Proyectos/mcp-go-context/Memoria/smoke-test-memoria.md"})
        if read.startswith("ERROR"):
            print("ERR vault-read: la nota de la memoria no existe")
            failures += 1
        else:
            print("OK  vault-read: nota de memoria presente en la bóveda")

        # Limpieza: la prueba no debe dejar residuos.
        client.call("delete-memory", {"key": "smoke-test-memoria"})
        # El handoff se borra del store de continuidad y su nota de la bóveda.
        client.call("delete-handoff", {"path": args.path, "handoffId": smoke_handoff})
        # Un handoff en conflicto genera una nota aparte: también se borra.
        listed = client.call("vault-list", {"type": "handoff", "limit": 50})
        for line in listed.splitlines():
            marker = "`"
            if marker not in line:
                continue
            note = line.split(marker)[1]
            if "/smoke-test" in note and note.endswith(".md"):
                client.call("obsidian-delete", {"path": note})
        print("--  limpieza de los artefactos de prueba hecha")

    finally:
        client.close()

    print("\nFALLOS:", failures)
    return 1 if failures else 0


if __name__ == "__main__":
    raise SystemExit(main())
