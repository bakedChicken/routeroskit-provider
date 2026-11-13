# Module options generated from a RouterOS schema (schema/README.org).
#
# Every menu path becomes an attribute path: /ip/firewall/filter is ip.firewall.filter.
#   singleton           submodule of property options             ip.dns.allow-remote-requests = true;
#   list, fixed         attrs of entries keyed by the user        ip.address.lan = { ... };
#   list, ordered       list of entries; order is meaningful      ip.firewall.filter = [ { ... } ];
#   none / path         namespace for child menus                 ip.firewall
# A child menu sits under its parent, except where the parent cannot hold it (the parent is an
# ordered list, or a singleton with a property of the child's name): then it is the parent's
# sibling "<parent>/<child>", as in interface.bridge."port/mst-override".
{
  lib,
  types,
}: schema: let
  inherit (lib) mkOption;
  t = lib.types;

  byPath = lib.listToAttrs (map (m: lib.nameValuePair m.path m) schema.menus);
  childrenOf = lib.groupBy (m: dirOf m.path) schema.menus;
  kids = path: childrenOf.${path} or [];
  base = baseNameOf;

  isEntity = m: builtins.elem m.kind ["singleton" "list" "fixed"];
  isOrdered = m: m.kind == "list" && (m.ordered or false);
  configurable = lib.mapAttrs (p: m: isEntity m || builtins.any (c: configurable.${c.path}) (kids p)) byPath;
  configurableKids = m: builtins.filter (c: configurable.${c.path}) (kids m.path);

  writable = m: builtins.filter (p: !(p.readOnly or false) && (builtins.elem "add" p."in" || builtins.elem "set" p."in")) (m.properties or []);
  propNames = m: map (p: p.name) (writable m);

  # Children that become "<parent>/<child>" siblings instead of nesting under the parent.
  hoisted = m: c:
    isOrdered m || (m.kind == "singleton" && builtins.elem (base c.path) (propNames m));

  # The attribute path of a menu in the configuration.
  location = lib.mapAttrs (p: m: let
    parent = byPath.${dirOf p} or null;
  in
    if parent == null
    then [(base p)]
    else if hoisted parent m
    then lib.init location.${parent.path} ++ ["${lib.last location.${parent.path}}/${base p}"]
    else location.${parent.path} ++ [(base p)])
  byPath;

  propOption = m: p:
    mkOption {
      type = t.nullOr (types.propType p);
      default = null;
      description =
        "${m.path} ${p.name}"
        + lib.optionalString ((p.syntax or []) != []) (": " + lib.concatStringsSep "\n" p.syntax);
    };

  propOptions = m: lib.listToAttrs (map (p: lib.nameValuePair p.name (propOption m p)) (writable m));

  findOption = m:
    mkOption {
      type = t.nullOr (t.attrsOf (t.oneOf [t.bool t.int t.str]));
      default = null;
      example = {default-name = "ether1";};
      description = ''
        Selects an item of ${m.path} that already exists (a default or built-in one) by its
        readable properties. The entry is then set, never added or removed; in an ordered menu
        it keeps its place in the list.
      '';
    };

  entryType = m:
    t.submodule {
      options = propOptions m // {find = findOption m;};
    };

  # Options a menu contributes to its parent's submodule: itself and its hoisted children.
  innerOptions = m: lib.foldl' (acc: c: acc // menuOptions c) {} (builtins.filter (c: !(hoisted m c)) (configurableKids m));
  menuOptions = m: let
    inner = innerOptions m;
    outer = lib.foldl' (acc: c: acc // menuOptions c) {} (builtins.filter (hoisted m) (configurableKids m));
    name = base m.path;
    doc = "RouterOS menu ${m.path} (${m.kind}${lib.optionalString (isOrdered m) ", ordered"})";
    self =
      if m.kind == "singleton"
      then
        mkOption {
          type = t.submodule {options = propOptions m // inner;};
          default = {};
          description = doc;
        }
      else if isOrdered m
      then
        mkOption {
          type = t.listOf (entryType m);
          default = [];
          description = doc;
        }
      else if isEntity m
      then
        mkOption {
          type =
            if inner == {}
            then t.attrsOf (entryType m)
            else
              t.submodule {
                freeformType = t.attrsOf (entryType m);
                options = inner;
              };
          default = {};
          description = doc + lib.optionalString (inner != {}) "; entry keys must differ from the child menus ${lib.concatStringsSep ", " (builtins.attrNames inner)}";
        }
      else
        mkOption {
          type = t.submodule {options = inner;};
          default = {};
          description = doc;
        };
  in
    {${name} = self;} // lib.mapAttrs' (n: v: lib.nameValuePair "${name}/${n}" v) outer;

  # The property that identifies an item of a fixed menu (the provider's rule): name when it is
  # readable, else the read-only property named after the menu (/queue/interface: interface).
  fixedKey = m: let
    props = lib.listToAttrs (map (p: lib.nameValuePair p.name p) (m.properties or []));
    named = props.name or null;
    own = props.${base m.path} or null;
  in
    if m.kind != "fixed"
    then null
    else if named != null
    then
      if builtins.elem "get" named."in"
      then "name"
      else null
    else if own != null && builtins.elem "get" own."in" && !(builtins.elem "set" own."in") && !(builtins.elem "add" own."in")
    then base m.path
    else null;

  topLevel = builtins.filter (m: configurable.${m.path}) (kids "/");
in {
  options = lib.foldl' (acc: m: acc // menuOptions m) {} topLevel;

  # The menus that hold configuration, with what the renderers need to find them.
  menus = map (m:
    m
    // {
      location = location.${m.path};
      childNames = builtins.attrNames (innerOptions m);
      writable = lib.listToAttrs (map (p: lib.nameValuePair p.name p) (writable m));
      named = builtins.any (p: p.name == "name" && builtins.elem "add" p."in") (writable m);
      key = fixedKey m;
    })
  (builtins.filter isEntity schema.menus);
}
