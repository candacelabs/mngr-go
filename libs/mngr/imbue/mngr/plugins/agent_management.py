"""Expose the native mngr agent-management commands over MCP stdio."""

import json
import subprocess
import sys
from collections.abc import Sequence
from typing import Any
from typing import Final

import click

from imbue.mngr import hookimpl

# Resolve these from the actual CLI registration so optional commands are
# published only when their owning plugins are installed and enabled.
_AGENT_COMMANDS: Final = (
    "archive",
    "ask",
    "autocompact",
    "capture",
    "cleanup",
    "clone",
    "connect",
    "create",
    "destroy",
    "event",
    "exec",
    "file",
    "forward",
    "gc",
    "git",
    "label",
    "limit",
    "list",
    "message",
    "migrate",
    "observe",
    "pair",
    "rename",
    "rsync",
    "schedule",
    "snapshot",
    "start",
    "stop",
    "transcript",
    "usage",
    "wait",
)
_PROTOCOL_VERSIONS: Final = ("2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05")
_CLI_ENTRY_POINT: Final = 'from imbue.mngr.main import cli; cli(prog_name="mngr")'


def _tool(command_name: str, command: click.Command) -> dict[str, Any]:
    description = command.get_short_help_str(limit=160)
    usage = f"Use argv as for `mngr {command_name}`."
    if description:
        if not description.endswith((".", "!", "?")):
            description += "."
        usage = f"{description} {usage}"
    return {
        "name": command_name,
        "description": usage,
        "inputSchema": {
            "type": "object",
            "properties": {
                "argv": {
                    "type": "array",
                    "items": {"type": "string"},
                    "description": 'Arguments and flags, one CLI token per item. Pass ["--help"] for usage.',
                },
            },
            "additionalProperties": False,
        },
    }


def _result(exit_code: int, stdout: str = "", stderr: str = "") -> dict[str, Any]:
    result = {"exit_code": exit_code, "stdout": stdout, "stderr": stderr}
    return {
        "content": [{"type": "text", "text": json.dumps(result, ensure_ascii=False)}],
        "structuredContent": result,
        "isError": exit_code != 0,
    }


def _call_tool(name: str, arguments: object) -> dict[str, Any]:
    if not isinstance(arguments, dict) or arguments.keys() - {"argv"}:
        return _result(2, stderr="Expected an arguments object containing only argv.")
    argv = arguments.get("argv", [])
    if not isinstance(argv, list) or any(not isinstance(arg, str) or "\0" in arg for arg in argv):
        return _result(2, stderr="Expected argv to be an array of CLI argument strings.")

    try:
        completed = subprocess.run(
            [sys.executable, "-c", _CLI_ENTRY_POINT, name, *argv],
            stdin=subprocess.DEVNULL,
            capture_output=True,
            encoding="utf-8",
            errors="replace",
            check=False,
            start_new_session=True,
        )
    except (OSError, UnicodeError) as exc:
        return _result(1, stderr=str(exc))
    return _result(completed.returncode, completed.stdout, completed.stderr)


def _error(request_id: Any, code: int, message: str) -> dict[str, Any]:
    return {"jsonrpc": "2.0", "id": request_id, "error": {"code": code, "message": message}}


def _handle(request: object, tools: list[dict[str, Any]], tool_names: set[str]) -> dict[str, Any] | None:
    if not isinstance(request, dict) or request.get("jsonrpc") != "2.0":
        return _error(None, -32600, "Invalid Request")
    request_id = request.get("id")
    method = request.get("method")
    if not isinstance(method, str):
        return _error(request_id, -32600, "Invalid Request")
    if "id" not in request:
        return None
    params = request.get("params", {})
    if not isinstance(params, dict):
        return _error(request_id, -32602, "Invalid params")
    if method == "initialize":
        requested_version = params.get("protocolVersion")
        version = requested_version if requested_version in _PROTOCOL_VERSIONS else _PROTOCOL_VERSIONS[0]
        result = {
            "protocolVersion": version,
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "mngr-agent_management", "version": "1.0.0"},
        }
    elif method == "ping":
        result = {}
    elif method == "tools/list":
        result = {"tools": tools}
    elif method == "tools/call":
        name = params.get("name")
        if not isinstance(name, str) or name not in tool_names:
            return _error(request_id, -32602, "Unknown agent-management tool")
        result = _call_tool(name, params.get("arguments", {}))
    else:
        return _error(request_id, -32601, "Method not found")
    return {"jsonrpc": "2.0", "id": request_id, "result": result}


@click.command("agent-management-mcp")
@click.pass_context
def agent_management_mcp(ctx: click.Context) -> None:
    """Serve the mngr agent-management tools over MCP stdio."""
    root = ctx.find_root()
    assert isinstance(root.command, click.Group)
    commands = {
        name: command
        for name in _AGENT_COMMANDS
        if (command := root.command.get_command(root, name)) is not None and not command.hidden
    }
    tools = [_tool(name, command) for name, command in commands.items()]
    tool_names = set(commands)
    for line in sys.stdin:
        try:
            response = _handle(json.loads(line), tools, tool_names)
        except json.JSONDecodeError:
            response = _error(None, -32700, "Parse error")
        if response is not None:
            sys.stdout.write(json.dumps(response) + "\n")
            sys.stdout.flush()


@hookimpl
def register_cli_commands() -> Sequence[click.Command]:
    return [agent_management_mcp]
