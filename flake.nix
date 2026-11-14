{
  description = "butterbot: a terminal front end for coding agents";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = {
    self,
    nixpkgs,
  }: let
    systems = ["x86_64-linux" "aarch64-linux"];
    forAllSystems = function: nixpkgs.lib.genAttrs systems (system: function nixpkgs.legacyPackages.${system});
  in {
    packages = forAllSystems (pkgs: {
      default = pkgs.buildGoModule {
        pname = "butterbot";
        version = "0.1.0";
        src = self;
        vendorHash = "sha256-qQJGAPNDX9sUK8wSW0lidZDLHs0tFGu7q8MAtO+6AlY=";
        nativeCheckInputs = [pkgs.git];
        meta.mainProgram = "butterbot";
      };
    });

    overlays.default = final: prev: {
      butterbot = self.packages.${final.stdenv.hostPlatform.system}.default;
    };

    devShells = forAllSystems (pkgs: {
      default = pkgs.mkShell {
        packages = with pkgs; [go gopls golangci-lint delve];
      };
    });
  };
}
