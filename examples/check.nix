# checks.<system>.examples: both examples validate offline. The Nix example's flake outputs are
# evaluated with this flake as its rosform input and this nixpkgs; the OpenTofu example and the
# Nix example's main.tf.json then pass tofu init (the provider from a filesystem mirror) and
# tofu validate, which checks resource and attribute names and the provider's value checks.
{
  pkgs,
  provider,
  rosform,
}: let
  example = (import ./nix/flake.nix).outputs {
    nixpkgs = {
      inherit (pkgs) lib;
      legacyPackages.${pkgs.stdenv.hostPlatform.system} = pkgs;
    };
    inherit rosform;
  };
  rendered = example.packages.${pkgs.stdenv.hostPlatform.system};
  platform = "${pkgs.go.GOOS}_${pkgs.go.GOARCH}";
  mirror = pkgs.linkFarm "rosform-provider-mirror" [
    {
      name = "registry.opentofu.org/bakedchicken/rosform/${provider.version}/${platform}/terraform-provider-rosform_v${provider.version}";
      path = "${provider}/bin/terraform-provider-rosform";
    }
  ];
  tofurc = pkgs.writeText "tofurc" ''
    provider_installation {
      filesystem_mirror {
        path    = "${mirror}"
        include = ["registry.opentofu.org/bakedchicken/rosform"]
      }
    }
  '';
in
  pkgs.runCommand "rosform-examples" {
    nativeBuildInputs = [pkgs.opentofu];
    env.TF_CLI_CONFIG_FILE = tofurc;
    env.TF_IN_AUTOMATION = "1";
  } ''
    export HOME=$TMPDIR
    mkdir opentofu nix
    cp ${./opentofu/main.tf} opentofu/main.tf
    cp ${rendered.main-tf-json} nix/main.tf.json
    grep -q '^/ip firewall filter add' ${rendered.router-rsc}
    for d in opentofu nix; do
      (cd $d && tofu init -input=false -no-color >/dev/null && tofu validate -no-color)
    done
    cp ${rendered.router-rsc} $out
  ''
