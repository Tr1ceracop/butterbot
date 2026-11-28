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
        postInstall = ''
          ln -s butterbot $out/bin/bb
        '' + pkgs.lib.optionalString (pkgs.stdenv.buildPlatform.canExecute pkgs.stdenv.hostPlatform) ''
          $out/bin/butterbot completion bash | sed 's/-F __start_butterbot butterbot$/& bb/' > butterbot.bash
          $out/bin/butterbot completion zsh | sed '1,2s/ butterbot$/& bb/' > butterbot.zsh
          $out/bin/butterbot completion fish > butterbot.fish
          sed 's/^complete -c butterbot /complete -c bb /' butterbot.fish > bb.fish
          installShellCompletion --cmd butterbot butterbot.{bash,zsh,fish}
          installShellCompletion --cmd bb butterbot.bash bb.fish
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
