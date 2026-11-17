{
  description = "butterbot: a terminal front end for coding agents";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = {
    self,
    nixpkgs,
  }: let
    systems = ["x86_64-linux" "aarch64-linux"];
    forAllSystems = function: nixpkgs.lib.genAttrs systems (system: function nixpkgs.legacyPackages.${system});
    version = nixpkgs.lib.fileContents ./VERSION;
    commit = self.rev or self.dirtyRev or "unknown";
    appPkg = "git.tr1ceracop.de/gitea_admin/butterbot/internal/app";
  in {
    packages = forAllSystems (pkgs: {
      default = pkgs.buildGoModule {
        pname = "butterbot";
        inherit version;
        src = self;
        ldflags = ["-s" "-w" "-X ${appPkg}.Version=v${version}" "-X ${appPkg}.Commit=${commit}"];
        vendorHash = "sha256-qQJGAPNDX9sUK8wSW0lidZDLHs0tFGu7q8MAtO+6AlY=";
        nativeCheckInputs = [pkgs.git];
        nativeBuildInputs = [pkgs.installShellFiles];
        postInstall = pkgs.lib.optionalString (pkgs.stdenv.buildPlatform.canExecute pkgs.stdenv.hostPlatform) ''
          installShellCompletion --cmd butterbot \
            --bash <($out/bin/butterbot completion bash) \
            --zsh <($out/bin/butterbot completion zsh) \
            --fish <($out/bin/butterbot completion fish)
        '';
        meta.mainProgram = "butterbot";
      };
    });

    overlays.default = final: prev: {
      butterbot = self.packages.${final.stdenv.hostPlatform.system}.default;
    };

    devShells = forAllSystems (pkgs: {
      default = pkgs.mkShell {
        packages = with pkgs; [go gopls golangci-lint delve forgejo-mcp];
      };
    });
  };
}
