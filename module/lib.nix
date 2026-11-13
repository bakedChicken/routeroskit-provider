# rosform's Nix module library: options generated from a RouterOS schema, rendered as a RouterOS
# script and as the desired-state document the provider reads (module/README.org).
{lib}: let
  types = import ./types.nix {inherit lib;};
  mkOptions = import ./options.nix {inherit lib types;};
  render = import ./render.nix {inherit lib types;};
  bridge = import ./bridge.nix {inherit lib;};

  # The provider block of the OpenTofu configuration (tofu).
  providerOptions = {
    options.rosform.provider = let
      opt = type: description:
        lib.mkOption {
          type = lib.types.nullOr type;
          default = null;
          inherit description;
        };
    in {
      url = opt lib.types.str "Router base URL, such as https://192.0.2.1 (the provider's url).";
      username = opt lib.types.str "RouterOS user (the provider's username).";
      password_file = opt lib.types.str "File holding the password, read when tofu runs (the provider's password_file).";
      insecure = opt lib.types.bool "Skip TLS certificate verification (the provider's insecure).";
      timeout = opt lib.types.str "Timeout of each REST request, such as 30s (the provider's timeout).";
    };
  };
  # Nix integers are 64-bit signed: ranges that end at 2^64-1 are read as ending at 2^63-1.
  readSchema = file: builtins.fromJSON (builtins.replaceStrings ["18446744073709551615"] ["9223372036854775807"] (builtins.readFile file));
in {
  inherit (types) raw unset;
  inherit (bridge) toTofu resourceName;
  inherit readSchema;

  # evalRouter { schema = ../schema/routeros-7.25.json; modules = [ ./router.nix ]; }
  # schema is a path to a schema file or the parsed schema; resources the provider's resource map
  # (path or parsed), by default the committed one of the schema's RouterOS version. Returns the
  # evaluated configuration, its options, the desired-state document (as data and as JSON), the
  # script and the OpenTofu configuration for the provider (as data and as JSON).
  evalRouter = {
    schema,
    modules,
    specialArgs ? {},
    resources ? null,
  }: let
    s =
      if builtins.isAttrs schema
      then schema
      else readSchema schema;
    generated = mkOptions s;
    eval = lib.evalModules {
      specialArgs = {rosform = {inherit (types) raw unset;};} // specialArgs;
      modules = [{inherit (generated) options;} providerOptions] ++ modules;
    };
    out = render {
      schema = s;
      inherit (generated) menus;
      inherit (eval) config;
    };
    resourceMap =
      if builtins.isAttrs resources
      then resources
      else
        builtins.fromJSON (builtins.readFile (
          if resources != null
          then resources
          else ../schema + "/routeros-${s.routeros}.resources.json"
        ));
    tofu = bridge.toTofu {
      inherit (out) desired;
      resources = resourceMap;
      provider = eval.config.rosform.provider;
    };
  in {
    inherit (eval) config options;
    inherit (out) desired json rsc;
    inherit tofu;
    tofuJson = builtins.toJSON tofu;
  };
}
