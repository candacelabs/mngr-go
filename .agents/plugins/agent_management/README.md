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

The MCP server publishes the commands in the generated catalog that the local
CLI has registered. The Nix package enables all 31. [Generated catalog](https://github.com/candacelabs/mngr-go/blob/main/libs/mngr/imbue/mngr/plugins/agent_management_commands.json)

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
