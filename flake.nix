{
  description = "Pinned mngr CLI and native agent-management MCP server";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/d3b13ad75cc492690728f9307e443dec9ef9a20e";

  outputs =
    { nixpkgs, ... }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
      mngr = import ./nix/mngr.nix { inherit pkgs; };
    in
    {
      packages.${system} = {
        default = mngr;
        inherit mngr;
      };
      checks.${system}.agent_management = import ./nix/agent_management_check.nix {
        inherit pkgs mngr;
        catalog = ./libs/mngr/imbue/mngr/plugins/agent_management_commands.json;
      };
    };
}
