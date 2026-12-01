"""Exercise the agent-management stdio entry point and native CLI dispatch."""

import json
import os
import subprocess
import sys
from pathlib import Path
from typing import Any

import click
import pytest
from click.testing import CliRunner

from imbue.mngr.plugins.agent_management import agent_management_mcp
from imbue.mngr.utils.testing import tmux_session_cleanup


def _request(request_id: int, method: str, **params: Any) -> str:
    return json.dumps({"jsonrpc": "2.0", "id": request_id, "method": method, "params": params})


def _call(request_id: int, name: str, *argv: str) -> str:
    return _request(request_id, "tools/call", name=name, arguments={"argv": argv})


def test_catalog_contains_only_available_agent_commands() -> None:
    root = click.Group()
    root.add_command(agent_management_mcp)
    root.add_command(click.Command("list", short_help="List fixture agents"))
    root.add_command(click.Command("wait", hidden=True))
    root.add_command(click.Command("config"))
    runner = CliRunner()
    requests = [
        _request(1, "initialize", protocolVersion="2025-06-18"),
        '{"jsonrpc":"2.0","method":"notifications/initialized"}',
        _request(2, "tools/list"),
        _call(3, "config"),
        _request(4, "tools/call", name="list", arguments={"argv": "--help"}),
        "{",
    ]

    response = runner.invoke(root, ["agent-management-mcp"], input="\n".join(requests) + "\n")
    assert response.exit_code == 0, response.output
    init, catalog, unknown_tool, invalid_arguments, parse_error = map(json.loads, response.output.splitlines())
    assert init["result"]["protocolVersion"] == "2025-06-18"
    (tool,) = catalog["result"]["tools"]
    assert tool["name"] == "list"
    assert tool["description"] == "List fixture agents. Use argv as for `mngr list`."
    assert unknown_tool["error"]["code"] == -32602
    assert invalid_arguments["result"]["isError"]
    assert parse_error["error"]["code"] == -32700


@pytest.mark.tmux
@pytest.mark.rsync
@pytest.mark.timeout(60)
def test_native_agent_lifecycle_over_mcp(
    disable_remote_providers_for_subprocesses: Path,
    temp_git_repo: Path,
    temp_host_dir: Path,
    mngr_test_prefix: str,
    mngr_test_root_name: str,
) -> None:
    name = "mcp-fixture"
    env = {
        **os.environ,
        "MNGR_HOST_DIR": str(temp_host_dir),
        "MNGR_PREFIX": mngr_test_prefix,
        "MNGR_ROOT_NAME": mngr_test_root_name,
    }
    requests = [
        _request(0, "initialize", protocolVersion="2025-11-25"),
        '{"jsonrpc":"2.0","method":"notifications/initialized"}',
        _request(1, "tools/list"),
        _call(2, "create", name, "--type", "command", "--no-connect", "--no-ensure-clean", "--", "sleep", "600"),
        _call(3, "exec", name, "printf '%s' 'fixture $HOME'"),
        _call(4, "destroy", name),
        _call(5, "stop", name),
        _call(6, "list", "--provider", "local", "--format", "json"),
        _call(7, "destroy", name, "--force"),
        _call(8, "list", "--provider", "local", "--format", "json"),
    ]
    with tmux_session_cleanup(f"{mngr_test_prefix}{name}"):
        result = subprocess.run(
            [sys.executable, "-c", 'from imbue.mngr.main import cli; cli(prog_name="mngr")', "agent-management-mcp"],
            input="\n".join(requests) + "\n",
            capture_output=True,
            cwd=temp_git_repo,
            text=True,
            env=env,
            timeout=50,
            check=False,
        )
    assert result.returncode == 0, result.stderr
    responses = {response["id"]: response["result"] for response in map(json.loads, result.stdout.splitlines())}
    tools = {tool["name"]: tool for tool in responses[1]["tools"]}
    assert {"create", "exec", "destroy", "stop", "list"} <= tools.keys()
    assert tools["exec"]["description"].startswith("Execute a shell command on one or more agents' hosts.")
    for request_id in (2, 3, 5, 6, 7, 8):
        assert not responses[request_id]["isError"], responses[request_id]
    assert "fixture $HOME" in responses[3]["structuredContent"]["stdout"]
    assert responses[4]["isError"]
    stopped = json.loads(responses[6]["structuredContent"]["stdout"])["agents"]
    assert [(agent["name"], agent["state"]) for agent in stopped] == [(name, "STOPPED")]
    assert json.loads(responses[8]["structuredContent"]["stdout"])["agents"] == []
