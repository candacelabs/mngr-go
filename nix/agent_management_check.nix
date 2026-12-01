{ pkgs, mngr }:
pkgs.runCommand "mngr-agent_management" {
  nativeBuildInputs = [ pkgs.git pkgs.jq pkgs.tmux ];
} ''
  export HOME="$TMPDIR/home"
  export XDG_CONFIG_HOME="$TMPDIR/config"
  export MNGR_HOST_DIR="$TMPDIR/state"
  export MNGR_PROJECT_CONFIG_DIR="$TMPDIR/project-config"
  export MNGR_ROOT_NAME=mngr
  export MNGR_PREFIX=mcp-check-
  export MNGR_HEADLESS=1
  export TMUX_TMPDIR="$TMPDIR/tmux"
  export SHELL=${pkgs.bash}/bin/bash
  unset PYTHONPATH PYTHONHOME TMUX TMUX_PANE
  mkdir -p "$HOME" "$XDG_CONFIG_HOME" "$MNGR_HOST_DIR" "$MNGR_PROJECT_CONFIG_DIR" \
    "$TMUX_TMPDIR" "$TMPDIR/work" "$out"
  cat > "$MNGR_PROJECT_CONFIG_DIR/settings.local.toml" <<'TOML'
  [providers.modal]
  is_enabled = false
  TOML
  trap 'tmux kill-server 2>/dev/null || true' EXIT
  cd "$TMPDIR/work"
  git init --quiet --initial-branch=main
  git -c user.name=Fixture -c user.email=fixture@example.invalid commit --quiet --allow-empty -m fixture

  timeout 90 ${mngr}/bin/mngr agent-management-mcp > "$out/responses.jsonl" <<'MCP'
  {"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"nix-check","version":"1"}}}
  {"jsonrpc":"2.0","method":"notifications/initialized"}
  {"jsonrpc":"2.0","id":2,"method":"tools/list"}
  {"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create","arguments":{"argv":["fixture","--type","command","--no-connect","--no-ensure-clean","--","sleep","600"]}}}
  {"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"exec","arguments":{"argv":["fixture","printf '%s' 'fixture $HOME'"]}}}
  {"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"stop","arguments":{"argv":["fixture"]}}}
  {"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list","arguments":{"argv":["--provider","local","--format","json"]}}}
  {"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"destroy","arguments":{"argv":["fixture","--force"]}}}
  {"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"list","arguments":{"argv":["--provider","local","--format","json"]}}}
  MCP

  if ! jq -es '
    (map(.id) == [1, 2, 3, 4, 5, 6, 7, 8])
    and all(.[]; .jsonrpc == "2.0" and has("result") and (has("error") | not))
    and (.[0].result | .protocolVersion == "2025-11-25"
         and .serverInfo.name == "mngr-agent_management"
         and (.capabilities | has("tools")))
    and (.[1].result.tools |
         (map(.name) | sort) == [
           "archive", "ask", "autocompact", "capture", "cleanup", "clone",
           "connect", "create", "destroy", "event", "exec", "file", "forward",
           "gc", "git", "label", "limit", "list", "message", "migrate", "observe",
           "pair", "rename", "rsync", "schedule", "snapshot", "start", "stop",
           "transcript", "usage", "wait"
         ]
         and all(.[]; .inputSchema.properties.argv | .type == "array" and .items.type == "string"))
    and all(.[2:][]; .result.isError == false and .result.structuredContent.exit_code == 0)
    and (.[3].result.structuredContent.stdout | contains("fixture $HOME"))
    and ((.[5].result.structuredContent.stdout | fromjson | .agents | map({name, state}))
         == [{"name":"fixture","state":"STOPPED"}])
    and (.[7].result.structuredContent.stdout | fromjson | .agents == [])
  ' "$out/responses.jsonl"; then
    cat "$out/responses.jsonl" >&2
    exit 1
  fi
''
