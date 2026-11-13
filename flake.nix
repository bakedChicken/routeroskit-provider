{
  description = "rosform: declarative MikroTik RouterOS from the router's own schema";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    flake-parts.inputs.nixpkgs-lib.follows = "nixpkgs";
    treefmt-nix.url = "github:numtide/treefmt-nix";
    treefmt-nix.inputs.nixpkgs.follows = "nixpkgs";
  };

  outputs = inputs @ {flake-parts, ...}:
    flake-parts.lib.mkFlake {inherit inputs;} ({withSystem, ...}: {
      systems = ["aarch64-darwin" "x86_64-linux" "aarch64-linux"];

      imports = [inputs.treefmt-nix.flakeModule];

      perSystem = {
        config,
        pkgs,
        ...
      }: let
        # The provider's version (CHANGELOG.org). OpenTofu ignores version 0.0.0 in a filesystem mirror.
        version = "0.1.0";
      in {
        packages.rosform-provider = pkgs.buildGoModule {
          pname = "terraform-provider-rosform";
          inherit version;
          src = ./.;
          vendorHash = "sha256-la8L9uqtWfS6x3HGOctXiN6NwsSJeI5f9b6D06VEDIk=";
          subPackages = ["cmd/terraform-provider-rosform"];
          ldflags = ["-s" "-w" "-X main.version=${version}"];
          doCheck = false;
          meta.license = pkgs.lib.licenses.mpl20;
        };

        packages.default = config.packages.rosform-provider;

        # Registry release archives for linux and darwin, amd64 and arm64 (docs/releasing.org).
        packages.release = pkgs.callPackage ./nix/release.nix {provider = config.packages.rosform-provider;};

        packages.rosform-schema = pkgs.buildGoModule {
          pname = "rosform-schema";
          version = "0.0.0";
          src = ./.;
          vendorHash = "sha256-la8L9uqtWfS6x3HGOctXiN6NwsSJeI5f9b6D06VEDIk=";
          subPackages = ["cmd/rosform-schema"];
          ldflags = ["-s" "-w"];
          doCheck = false;
          meta.license = pkgs.lib.licenses.mpl20;
        };

        packages.rosform-import = pkgs.buildGoModule {
          pname = "rosform-import";
          version = "0.0.0";
          src = ./.;
          vendorHash = "sha256-la8L9uqtWfS6x3HGOctXiN6NwsSJeI5f9b6D06VEDIk=";
          subPackages = ["cmd/rosform-import"];
          ldflags = ["-s" "-w"];
          doCheck = false;
          meta.license = pkgs.lib.licenses.mpl20;
        };

        checks.build = config.packages.rosform-provider;
        checks.module = (import ./module {inherit pkgs;}).check;
        checks.release = config.packages.release;
        checks.examples = import ./examples/check.nix {
          inherit pkgs;
          provider = config.packages.rosform-provider;
          rosform = inputs.self;
        };

        checks.go-test = pkgs.buildGoModule {
          pname = "rosform-go-test";
          version = "0.0.0";
          src = ./.;
          vendorHash = "sha256-la8L9uqtWfS6x3HGOctXiN6NwsSJeI5f9b6D06VEDIk=";
          doCheck = true;
        };

        packages.chr-image = pkgs.callPackage ./nix/chr-image.nix {};

        treefmt = {
          projectRootFile = "flake.nix";
          programs.gofumpt.enable = true;
          programs.alejandra.enable = true;
        };

        devShells.default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.gopls
            pkgs.opentofu
            pkgs.golangci-lint
            pkgs.nix-unit
            config.treefmt.build.wrapper
          ];
        };
      };

      # NixOS VM tests need a Linux builder with kvm; they exist for x86_64-linux only.
      flake.checks.x86_64-linux.chr = withSystem "x86_64-linux" ({
        config,
        pkgs,
        ...
      }:
        import ./nix/tests/chr.nix {
          inherit pkgs;
          chrImage = config.packages.chr-image;
        });

      flake.checks.x86_64-linux.provider = withSystem "x86_64-linux" ({
        config,
        pkgs,
        ...
      }:
        import ./nix/tests/provider.nix {
          inherit pkgs;
          chrImage = config.packages.chr-image;
          provider = config.packages.rosform-provider;
        });

      flake.checks.x86_64-linux.schema = withSystem "x86_64-linux" ({
        config,
        pkgs,
        ...
      }:
        import ./nix/tests/schema.nix {
          inherit pkgs;
          chrImage = config.packages.chr-image;
          rosformSchema = config.packages.rosform-schema;
        });

      flake.checks.x86_64-linux.module-apply = withSystem "x86_64-linux" ({
        config,
        pkgs,
        ...
      }:
        import ./module/tests/chr.nix {
          inherit pkgs;
          chrImage = config.packages.chr-image;
        });

      flake.checks.x86_64-linux.coverage = withSystem "x86_64-linux" ({
        config,
        pkgs,
        ...
      }:
        import ./nix/tests/coverage.nix {
          inherit pkgs;
          chrImage = config.packages.chr-image;
          provider = config.packages.rosform-provider;
          importer = config.packages.rosform-import;
        });

      flake.lib = (import ./module {inherit (inputs.nixpkgs) lib;}).lib;
    });
}
