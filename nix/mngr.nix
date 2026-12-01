{ pkgs }:
let
  inherit (pkgs) lib;
  sourceRoot = ../.;
  pluginRoot = sourceRoot + "/.agents/plugins";
  version = (lib.importTOML (sourceRoot + "/libs/mngr/pyproject.toml")).project.version;

  fetchTool =
    repo: rev: sha256:
    builtins.fetchTarball {
      url = "https://github.com/${repo}/archive/${rev}.tar.gz";
      inherit sha256;
    };

  pyproject-nix = import (fetchTool "nix-community/pyproject.nix"
    "bf7d4b1d6de61db02fd4e748395634f03006e5de"
    "sha256-NPWgb6H4arnWyTKvYIys5U0xqd5QY74Z+lyTJA+7XGY="
  ) { inherit lib; };
  uv2nixSrc = fetchTool "pyproject-nix/uv2nix"
    "c361746c7d630d98b972378290547c8d35542a7a"
    "sha256-3CE1CEwprYlHRlRVkXDkhqec0jjF9Cti7tdk8vVDsCM=";
  uv2nix.lib = import (uv2nixSrc + "/lib") { inherit lib pyproject-nix; };
  buildSystems = import (fetchTool "pyproject-nix/build-system-pkgs"
    "7bff980f37fc24e09dbc986643719900c139bf12"
    "sha256-MbXylBTkWqVm8/VYjoULtMoVRgWBN1gSHbeRKsOsPlU="
  ) { inherit lib pyproject-nix uv2nix; };

  lock = lib.importTOML (sourceRoot + "/uv.lock");
  workspace = uv2nix.lib.workspace.loadWorkspace {
    workspaceRoot = sourceRoot;
    # The pinned importer predates parts of uv lock revision 5. Keep the
    # resolved sources, versions and runtime edges, including optional extras.
    uvLock = lock // {
      options = builtins.intersectAttrs {
        resolution-mode = null;
        exclude-newer = null;
        prerelease-mode = null;
      } lock.options;
      manifest = { inherit (lock.manifest) members; };
      package = map (entry: builtins.removeAttrs entry [ "dev-dependencies" ]) lock.package;
    };
  };
  dependencies = {
    imbue-mngr = [ ];
    imbue-mngr-autocompact = [ ];
    imbue-mngr-file = [ ];
    imbue-mngr-forward = [ ];
    imbue-mngr-pair = [ ];
    imbue-mngr-schedule = [ ];
    imbue-mngr-usage = [ ];
    imbue-mngr-wait = [ ];
  };
  pythonSet = (pkgs.callPackage pyproject-nix.build.packages {
    python = pkgs.python313;
  }).overrideScope (lib.composeManyExtensions [
    buildSystems.wheel
    (workspace.mkPyprojectOverlay {
      inherit dependencies;
      sourcePreference = "wheel";
    })
  ]);
  venv = pythonSet.mkVirtualEnv "mngr-env-${version}" dependencies;

  runtimePath = lib.makeBinPath (with pkgs; [
    bash
    coreutils
    findutils
    gawk
    git
    gnugrep
    gnused
    jq
    openssh
    procps
    rsync
    tmux
  ]);
in
pkgs.runCommand "mngr-${version}" {
  nativeBuildInputs = [ pkgs.makeWrapper ];
  meta = {
    description = "Manage agents and expose their commands over MCP";
    homepage = "https://github.com/imbue-ai/mngr";
    license = lib.licenses.mit;
    mainProgram = "mngr";
  };
} ''
  mkdir -p "$out/bin" "$out/share/licenses/mngr"
  makeWrapper ${venv}/bin/mngr "$out/bin/mngr" --prefix PATH : ${runtimePath}
  install -m 644 ${sourceRoot}/LICENSE "$out/share/licenses/mngr/"
  install -Dm644 ${pluginRoot}/marketplace.json "$out/share/mngr/.agents/plugins/marketplace.json"
  cp -r ${pluginRoot}/agent_management "$out/share/mngr/.agents/plugins/"
''
