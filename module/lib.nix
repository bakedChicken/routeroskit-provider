# rosform's Nix module library: options generated from a RouterOS schema, rendered as a RouterOS
# script and as the desired-state document the provider reads (module/README.org).
{lib}: let
  types = import ./types.nix {inherit lib;};
  mkOptions = import ./options.nix {inherit lib types;};
  render = import ./render.nix {inherit lib types;};
  # Nix integers are 64-bit signed: ranges that end at 2^64-1 are read as ending at 2^63-1.
  readSchema = file: builtins.fromJSON (builtins.replaceStrings ["18446744073709551615"] ["9223372036854775807"] (builtins.readFile file));
in {
  inherit (types) raw;
  inherit readSchema;

  # evalRouter { schema = ../schema/routeros-7.25.json; modules = [ ./router.nix ]; }
  # schema is a path to a schema file or the parsed schema. Returns the evaluated configuration,
  # its options, the desired-state document (as data and as JSON) and the script.
  evalRouter = {
    schema,
    modules,
    specialArgs ? {},
  }: let
    s =
      if builtins.isAttrs schema
      then schema
      else readSchema schema;
    generated = mkOptions s;
    eval = lib.evalModules {
      specialArgs = {rosform = {inherit (types) raw;};} // specialArgs;
      modules = [{inherit (generated) options;}] ++ modules;
    };
    out = render {
      schema = s;
      inherit (generated) menus;
      inherit (eval) config;
    };
  in {
    inherit (eval) config options;
    inherit (out) desired json rsc;
  };
}
