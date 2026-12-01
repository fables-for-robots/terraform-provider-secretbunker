{
  description = "terraform-provider-secretbunker";
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";

    systems.url = "github:nix-systems/default";

    gonixgo = {
      url = "github:draganm/gonixgo/v0.2.0";
      inputs.nixpkgs.follows = "nixpkgs";
      inputs.systems.follows = "systems";
    };
  };

  outputs = { self, nixpkgs, systems, gonixgo, ... }:
    let
      eachSystem = f:
        nixpkgs.lib.genAttrs (import systems)
        (system: f system nixpkgs.legacyPackages.${system});

      version = self.shortRev or self.dirtyShortRev or "dev";
    in {

      # Evaluating a gonixgo package runs `gonixgo resolve` through
      # builtins.exec, so every command that touches `packages` needs
      #   --option allow-unsafe-native-code-during-evaluation true
      packages = eachSystem (system: pkgs:
        let
          goEnv = gonixgo.lib.mkGoEnv {
            inherit pkgs;
            go = pkgs.buildPackages.go_1_26;
          };
        in {
          default = goEnv.buildGoApplication {
            pname = "terraform-provider-secretbunker";
            src = ./.;
            subPackages = [ "." ];
            CGO_ENABLED = 0;
            ldflags = [ "-X main.version=${version}" ];
            meta.license = pkgs.lib.licenses.agpl3Plus;
          };
        });

      devShells = eachSystem (system: pkgs: {
        default = pkgs.mkShell {
          hardeningDisable = [ "all" ];

          packages = with pkgs; [ go_1_26 opentofu ];
        };
      });
    };
}
