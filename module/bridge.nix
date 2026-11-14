{lib}: let
  inherit (builtins) concatStringsSep filter listToAttrs;

  resourceName = key: let
    s = lib.concatMapStrings (c:
      if builtins.match "[A-Za-z0-9_-]" c != null
      then c
      else "_") (lib.stringToCharacters key);
  in
    if builtins.match "[A-Za-z_].*" s != null
    then s
    else "_" + s;

  boolOf = v:
    if v == "yes" || v == "true"
    then true
    else if v == "no" || v == "false"
    then false
    else v;
in {
  inherit resourceName;

  toTofu = {
    desired,
    resources,
    provider,
  }: let
    fail = path: msg: throw "rosform bridge: ${path}: ${msg}";

    menuResources = m: let
      r = resources.menus.${m.path} or (fail m.path "the provider has no resource for this menu");
      attr = name: r.attributes.${name} or (fail m.path "the provider cannot set ${name}");
      value = name: v:
        if builtins.elem name r.bools
        then boolOf v
        else v;
      props = ps: lib.mapAttrs' (n: v: lib.nameValuePair (attr n) (value n v)) ps;
      withUnset = x: lib.optionalAttrs (x ? unset) {inherit (x) unset;};
      entryBody = e:
        props e.properties
        // withUnset e
        // lib.optionalAttrs (e.identity.by == "find") {
          find = lib.mapAttrs (_: v: let
            b = boolOf v;
          in
            if builtins.isBool b
            then lib.boolToString b
            else v)
          e.identity.where;
        }
        // lib.optionalAttrs (builtins.elem e.identity.by ["name" "key"] && r.kind == "fixed") {${attr r.key} = e.identity.value;};
      entries = m.entries;
      named = map (e: lib.nameValuePair (resourceName e.key) (entryBody e)) entries;
      names = map (x: x.name) named;
      dups = lib.unique (filter (n: lib.count (x: x == n) names > 1) names);
    in
      if m.kind == "singleton"
      then {this = props m.properties // withUnset m;}
      else if r.kind == "table"
      then {this.rules = map entryBody entries;}
      else if dups != []
      then fail m.path "entry keys give the same resource name ${concatStringsSep ", " dups}"
      else listToAttrs named;

    byType = lib.foldl' (acc: m: let
      t = resources.menus.${m.path}.type or (fail m.path "the provider has no resource for this menu");
    in
      acc // {${t} = (acc.${t} or {}) // menuResources m;}) {}
    desired.menus;
  in
    if desired.format != 2
    then throw "rosform bridge: desired-state format ${toString desired.format}, want 2"
    else {
      terraform.required_providers.rosform.source = "bakedchicken/rosform";
      provider.rosform = lib.filterAttrs (_: v: v != null) provider;
      resource = byType;
    };
}
