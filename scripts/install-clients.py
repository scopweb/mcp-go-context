#!/usr/bin/env python3
"""Instala el servidor mcp-go-context en todos los clientes MCP locales.

Clientes soportados:
  - Claude Code   (~/.claude.json, ámbito de usuario + hooks en ~/.claude/settings.json)
  - Claude Desktop(%APPDATA%/Claude/claude_desktop_config.json)
  - OpenCode      (~/.config/opencode/opencode.jsonc)
  - MiniMax Code  (~/.minimax/mcp.json)

Cada fichero se copia a .bak-<marca de tiempo> antes de tocarlo.

Uso:
  python scripts/install-clients.py [--binary RUTA] [--config RUTA] [--dry-run]
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import sys
import time
from pathlib import Path

DEFAULT_BINARY = r"C:\MCPs\clone\mcp-go-context\bin\mcp-context-server.exe"
DEFAULT_CONFIG = str(Path.home() / ".mcp-go-context" / "config.json")

HOOKS_DIR = Path.home() / ".claude" / "hooks"


def backup(path: Path) -> Path:
    stamp = time.strftime("%Y%m%d-%H%M%S")
    target = path.with_name(path.name + f".bak-{stamp}")
    shutil.copy2(path, target)
    return target


def load_json(path: Path):
    text = path.read_text(encoding="utf-8-sig")
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        return json.loads(strip_jsonc(text))


def strip_jsonc(text: str) -> str:
    """Elimina comentarios // y /* */ fuera de las cadenas."""
    out = []
    i = 0
    in_string = False
    while i < len(text):
        ch = text[i]
        if in_string:
            out.append(ch)
            if ch == "\\" and i + 1 < len(text):
                out.append(text[i + 1])
                i += 2
                continue
            if ch == '"':
                in_string = False
            i += 1
            continue
        if ch == '"':
            in_string = True
            out.append(ch)
            i += 1
            continue
        if text.startswith("//", i):
            while i < len(text) and text[i] != "\n":
                i += 1
            continue
        if text.startswith("/*", i):
            end = text.find("*/", i + 2)
            i = len(text) if end < 0 else end + 2
            continue
        out.append(ch)
        i += 1
    return "".join(out)


def write_json(path: Path, data) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


def server_entry(binary: str, config: str) -> dict:
    return {
        "command": binary,
        "args": ["--transport", "stdio", "--config", config],
        "env": {},
    }


def same_entry(current, desired) -> bool:
    """Compara sólo lo que importa: comando y argumentos."""
    if not isinstance(current, dict):
        return False
    return current.get("command") == desired["command"] and current.get("args") == desired["args"]


def update_claude_code(binary: str, config: str, dry_run: bool) -> bool:
    path = Path.home() / ".claude.json"
    if not path.exists():
        print(f"  ! {path} no existe, se omite Claude Code")
        return False
    data = load_json(path)
    servers = data.setdefault("mcpServers", {})
    if same_entry(servers.get("mcp-go-context"), server_entry(binary, config)):
        print("  = Claude Code ya estaba configurado")
    else:
        print(f"  + Claude Code: mcpServers.mcp-go-context ({path})")
        if not dry_run:
            backup(path)
            servers["mcp-go-context"] = server_entry(binary, config)
            write_json(path, data)
    return True


def update_claude_desktop(binary: str, config: str, dry_run: bool) -> bool:
    path = Path(os.environ.get("APPDATA", "")) / "Claude" / "claude_desktop_config.json"
    if not path.exists():
        print(f"  ! {path} no existe, se omite Claude Desktop")
        return False
    data = load_json(path)
    servers = data.setdefault("mcpServers", {})
    if same_entry(servers.get("mcp-go-context"), server_entry(binary, config)):
        print("  = Claude Desktop ya estaba configurado")
    else:
        print(f"  + Claude Desktop: mcpServers.mcp-go-context ({path})")
        if not dry_run:
            backup(path)
            servers["mcp-go-context"] = server_entry(binary, config)
            write_json(path, data)
    return True


def update_opencode(binary: str, config: str, dry_run: bool) -> bool:
    path = Path.home() / ".config" / "opencode" / "opencode.jsonc"
    if not path.exists():
        print(f"  ! {path} no existe, se omite OpenCode")
        return False
    data = load_json(path)
    servers = data.setdefault("mcp", {})
    entry = servers.get("mcp-go-context", {})
    desired = {
        "enabled": True,
        "type": "local",
        "command": [binary, "--transport", "stdio", "--config", config],
    }
    if entry == desired:
        print("  = OpenCode ya estaba configurado")
    else:
        print(f"  + OpenCode: mcp.mcp-go-context ({path})")
        if not dry_run:
            backup(path)
            servers["mcp-go-context"] = desired
            write_json(path, data)
    return True


def update_minimax(binary: str, config: str, dry_run: bool) -> bool:
    path = Path.home() / ".minimax" / "mcp.json"
    if not path.exists():
        print(f"  ! {path} no existe, se omite MiniMax Code")
        return False
    data = load_json(path)
    servers = data.setdefault("mcpServers", {})
    current = servers.get("mcp-go-context", {})
    desired = {
        "type": "stdio",
        "enabled": True,
        "configured": True,
        "builtin": False,
        "description": "Memoria compartida y bóveda de contexto entre clientes MCP",
        "command": binary,
        "args": ["--transport", "stdio", "--config", config],
    }
    if current.get("command") == desired["command"] and current.get("args") == desired["args"]:
        print("  = MiniMax Code ya estaba configurado")
    else:
        print(f"  + MiniMax Code: mcpServers.mcp-go-context ({path})")
        if not dry_run:
            backup(path)
            servers["mcp-go-context"] = desired
            write_json(path, data)
    return True


CLAUDE_HOOK_BLOCK = {
    "hooks": {
        "SessionStart": [
            {
                "matcher": "startup|resume|clear",
                "hooks": [
                    {
                        "type": "command",
                        "command": "C:\\Program Files\\PowerShell\\7\\pwsh.exe",
                        "args": [
                            "-NoProfile",
                            "-ExecutionPolicy",
                            "Bypass",
                            "-File",
                            str(HOOKS_DIR / "memory-session-start.ps1"),
                        ],
                        "timeout": 30,
                    }
                ],
            }
        ],
        "Stop": [
            {
                "matcher": "*",
                "hooks": [
                    {
                        "type": "command",
                        "command": "C:\\Program Files\\PowerShell\\7\\pwsh.exe",
                        "args": [
                            "-NoProfile",
                            "-ExecutionPolicy",
                            "Bypass",
                            "-File",
                            str(HOOKS_DIR / "memory-session-stop.ps1"),
                        ],
                        "timeout": 30,
                    }
                ],
            }
        ],
    }
}


def update_claude_hooks(dry_run: bool) -> bool:
    path = Path.home() / ".claude" / "settings.json"
    if not path.exists():
        print(f"  ! {path} no existe, se omite Claude Code hooks")
        return False
    data = load_json(path)
    hooks = data.setdefault("hooks", {})
    changed = False
    for event, blocks in CLAUDE_HOOK_BLOCK["hooks"].items():
        existing = hooks.get(event, [])
        if any("memory-session" in json.dumps(block) for block in existing):
            print(f"  = hook {event} ya instalado")
            continue
        hooks[event] = existing + blocks
        print(f"  + hook Claude Code: {event}")
        changed = True
    if changed and not dry_run:
        backup(path)
        write_json(path, data)
    return True


def install_hook_scripts(binary: str, dry_run: bool) -> None:
    HOOKS_DIR.mkdir(parents=True, exist_ok=True)

    session_start = f'''# Restaura el contexto compartido al iniciar una sesión de Claude Code.
# Escribe un briefing en el transcript para que el modelo lo lea de inmediato.
$ErrorActionPreference = "SilentlyContinue"
try {{
    $raw = [Console]::In.ReadToEnd()
    if ($raw) {{ $raw = $raw.TrimStart([char]0xFEFF) }}
    $cwd = ""
    if ($raw) {{
        $payload = $raw | ConvertFrom-Json
        if ($payload.cwd) {{ $cwd = [string]$payload.cwd }}
    }}
    if (-not $cwd) {{ $cwd = (Get-Location).Path }}
    if (-not (Test-Path -LiteralPath $cwd)) {{ exit 0 }}
    $exe = "{binary}"
    if (-not (Test-Path -LiteralPath $exe)) {{ exit 0 }}
    $brief = & $exe vault brief --path "$cwd" --config "{DEFAULT_CONFIG}" 2>$null
    if ($brief) {{
        Write-Output "## Contexto compartido (mcp-go-context)`n$brief"
    }}
}} catch {{ }}
exit 0
'''

    session_stop = f'''# Guarda el estado del trabajo al terminar una sesión de Claude Code.
$ErrorActionPreference = "SilentlyContinue"
try {{
    $raw = [Console]::In.ReadToEnd()
    if ($raw) {{ $raw = $raw.TrimStart([char]0xFEFF) }}
    $cwd = ""
    $transcript = ""
    if ($raw) {{
        $payload = $raw | ConvertFrom-Json
        if ($payload.cwd) {{ $cwd = [string]$payload.cwd }}
        if ($payload.transcript_path) {{ $transcript = [string]$payload.transcript_path }}
    }}
    if (-not $cwd) {{ $cwd = (Get-Location).Path }}
    if (-not (Test-Path -LiteralPath $cwd)) {{ exit 0 }}
    $exe = "{binary}"
    if (-not (Test-Path -LiteralPath $exe)) {{ exit 0 }}
    $args = @("checkpoint", "--path", $cwd, "--event", "stop", "--client", "claude-code", "--config", "{DEFAULT_CONFIG}")
    if ($transcript) {{ $args += @("--transcript", $transcript) }}
    & $exe @args | Out-Null
}} catch {{ }}
exit 0
'''

    for name, content in (("memory-session-start.ps1", session_start), ("memory-session-stop.ps1", session_stop)):
        target = HOOKS_DIR / name
        if dry_run:
            print(f"  = escribiría {target}")
            continue
        target.write_text(content, encoding="utf-8")
        print(f"  + hook escrito {target}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Instala mcp-go-context en los clientes MCP locales")
    parser.add_argument("--binary", default=DEFAULT_BINARY, help="ruta del ejecutable")
    parser.add_argument("--config", default=DEFAULT_CONFIG, help="ruta del fichero de configuración")
    parser.add_argument("--dry-run", action="store_true", help="no escribe nada")
    args = parser.parse_args()

    binary = str(Path(args.binary))
    config = str(Path(args.config))

    if not Path(binary).exists():
        print(f"! no encuentro el ejecutable {binary}", file=sys.stderr)
        return 1

    print("Instalando mcp-go-context:")
    update_claude_code(binary, config, args.dry_run)
    update_claude_desktop(binary, config, args.dry_run)
    update_opencode(binary, config, args.dry_run)
    update_minimax(binary, config, args.dry_run)
    install_hook_scripts(binary, args.dry_run)
    update_claude_hooks(args.dry_run)

    print("\nReinicia Claude Desktop, Claude Code, OpenCode y MiniMax Code para cargar el servidor nuevo.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
