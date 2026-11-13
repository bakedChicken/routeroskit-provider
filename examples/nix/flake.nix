# A minimal flake that describes one router with the rosform Nix module and renders it as a
# RouterOS script and as OpenTofu configuration for the provider.
# docs/getting-started-nix.org walks through it.
#
#   nix build .#main-tf-json && cp result main.tf.json && tofu init && tofu plan
#   nix build .#router-rsc     # the same router as a RouterOS script
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    rosform.url = "github:bakedChicken/rosform";
    rosform.inputs.nixpkgs.follows = "nixpkgs";
  };

  outputs = {
    nixpkgs,
    rosform,
    ...
  }: let
    router = rosform.lib.evalRouter {
      schema = "${rosform}/schema/routeros-7.25.json";
      modules = [./router.nix];
    };
    systems = ["x86_64-linux" "aarch64-linux" "aarch64-darwin" "x86_64-darwin"];
  in {
    packages = nixpkgs.lib.genAttrs systems (system: let
      pkgs = nixpkgs.legacyPackages.${system};
    in {
      main-tf-json = pkgs.writeText "main.tf.json" router.tofuJson;
      router-rsc = pkgs.writeText "router.rsc" router.rsc;
    });
  };
}
