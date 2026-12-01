# mngr agent management for Codex

On x86-64 Linux with Nix flakes enabled, install mngr from the repository root.
The package includes the seven optional plugins listed below.

```sh
nix profile install .#mngr
mngr --version
```

Make sure the Nix profile's `bin` directory is on the PATH inherited by Codex.
From the same repository root, register the marketplace bundled in the Nix
package, install the plugin, and start Codex.

```sh
mngr_package=$(nix build .#mngr --no-link --print-out-paths)
codex plugin marketplace add "$mngr_package/share/mngr"
codex plugin add agent_management@mngr
codex
```

The MCP server publishes the following mngr commands.

- Lifecycle and selection — `archive`, `cleanup`, `clone`, `create`, `destroy`,
  `gc`, `label`, `limit`, `list`, `migrate`, `rename`, `start`, `stop`
- Interaction and inspection — `ask`, `capture`, `connect`, `event`, `exec`,
  `message`, `observe`, `transcript`
- Workspace and state — `git`, `rsync`, `snapshot`
- Optional native plugins — `autocompact`, `file`, `forward`, `pair`,
  `schedule`, `usage`, `wait`

Each tool accepts an `argv` array containing the arguments after the command name.
For example, call `list` with `{"argv":["--provider","local","--format","json"]}`.
Use `{"argv":["--help"]}` for the command's flags and subcommands.

Tools run through the local mngr CLI with its installed plugins and configuration.
MCP returns the CLI's stdout, stderr, and exit code when the command exits.
Calls have no terminal or interactive input. Commands requiring confirmation or
a terminal retain their CLI behavior in that environment. Use the CLI directly
for interactive sessions or streaming output.

Run `nix flake check` from the repository root to verify the catalog and
exercise a local agent lifecycle through the packaged MCP server.
