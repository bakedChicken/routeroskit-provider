# Renders an evaluated configuration as the desired-state document and as a RouterOS script.
# Formats and the identity scheme: module/README.org.
{
  lib,
  types,
}: {
  schema,
  menus,
  config,
}: let
  inherit (builtins) elem filter attrNames length concatStringsSep;

  order = import ./order.nix;
  rank = lib.listToAttrs (lib.imap0 (i: p: lib.nameValuePair p i) order);
  sortedMenus = lib.sort (a: b: let
    ra = rank.${a.path} or 100000;
    rb = rank.${b.path} or 100000;
  in
    if ra != rb
    then ra < rb
    else a.path < b.path)
  menus;

  fail = m: msg: throw "rosform: ${m.path}: ${msg}";

  # Non-null properties of one entry, rendered, checked against the command that writes them.
  propsOf = m: verb: what: e:
    lib.mapAttrs (n: v: let
      p = m.writable.${n};
    in
      if !(elem verb p."in")
      then fail m "${what}: property ${n} cannot be given to ${verb} (it is only in ${concatStringsSep ", " p."in"})"
      else types.render v)
    (lib.filterAttrs (n: v: m.writable ? ${n} && v != null) e);

  findOf = m: what: f:
    lib.mapAttrs (n: v:
      if !(builtins.any (p: p.name == n) (m.properties or []))
      then fail m "${what}: find uses ${n}, which is not a property of the menu"
      else types.render v)
    f;

  # Atoms of every value, for ordering adds that refer to each other by name.
  refsOf = props:
    lib.concatMap (v: map (lib.removePrefix "!") (lib.splitString "," v))
    (lib.attrValues (removeAttrs props ["name" "comment"]));

  # Kahn's algorithm, smallest key first among the ready entries: deterministic, and an entry
  # that names another entry of the same menu (interface list include=LAN) comes after it.
  orderAdds = m: entries: let
    names = map (e: e.identity.value) entries;
    deps = e: filter (n: n != e.identity.value && elem n names && elem n (refsOf e.properties)) names;
    go = remaining: done:
      if remaining == []
      then []
      else let
        ready = filter (e: lib.all (d: elem d done) (deps e)) remaining;
      in
        if ready == []
        then fail m "entries ${concatStringsSep ", " (map (e: e.key) remaining)} refer to each other in a cycle"
        else let
          x = builtins.head ready;
        in
          [x] ++ go (filter (e: e.key != x.key) remaining) (done ++ [x.identity.value]);
  in
    if m.named
    then go entries []
    else entries;

  checkUnique = m: entries: let
    vals = map (e: e.identity.value) (filter (e: e.identity.by == "name") entries);
    dups = lib.unique (filter (v: lib.count (x: x == v) vals > 1) vals);
  in
    if dups == []
    then entries
    else fail m "two entries have the name ${concatStringsSep ", " dups}";

  setEntry = m: key: e: let
    what = "entry ${key}";
  in {
    inherit key;
    identity =
      if e.find != null
      then {
        by = "find";
        where = findOf m what e.find;
      }
      else if m.key == null || m.key == "name"
      then {
        by = "name";
        value = key;
      }
      else {
        by = "key";
        property = m.key;
        value = key;
      };
    create = false;
    properties = propsOf m "set" what e;
  };

  addEntry = m: key: e: let
    what = "entry ${key}";
    props = propsOf m "add" what e;
  in
    if m.named
    then {
      inherit key;
      identity = {
        by = "name";
        value = props.name or key;
      };
      create = true;
      properties = {name = key;} // props;
    }
    else {
      inherit key;
      identity.by = "values";
      create = true;
      properties = props;
    };

  renderMenu = m: let
    value = lib.attrByPath m.location null config;
    base = {inherit (m) path kind;};
    entriesOf = v: removeAttrs v (m.childNames ++ ["_module"]);
  in
    if m.kind == "singleton"
    then let
      props = propsOf m "set" "" value;
    in
      if props == {}
      then null
      else base // {properties = props;}
    else if m.ordered or false
    then
      if value == []
      then null
      else
        base
        // {
          ordered = true;
          entries = lib.imap0 (i: e:
            if e.find != null
            then {
              identity = {
                by = "find";
                where = findOf m "entry ${toString (i + 1)}" e.find;
              };
              create = false;
              properties = propsOf m "set" "entry ${toString (i + 1)}" e;
            }
            else {
              identity = {
                by = "position";
                value = i;
              };
              create = true;
              properties = propsOf m "add" "entry ${toString (i + 1)}" e;
            })
          value;
        }
    else let
      es = entriesOf value;
      keys = attrNames es;
      sets = map (k: setEntry m k es.${k}) (filter (k: m.kind == "fixed" || es.${k}.find != null) keys);
      adds = map (k: addEntry m k es.${k}) (filter (k: m.kind != "fixed" && es.${k}.find == null) keys);
      all =
        filter (e: !(e.create == false && e.properties == {})) sets
        ++ orderAdds m (checkUnique m adds);
    in
      if all == []
      then null
      else
        base
        // {
          ordered = false;
          entries = all;
        };

  rendered = filter (x: x != null) (map renderMenu sortedMenus);

  desired = {
    format = 2;
    inherit (schema) routeros;
    menus = rendered;
  };

  # Console quoting: bare when the value is plain, else in double quotes with \ " $ ? escaped.
  quote = s:
    if builtins.match "[A-Za-z0-9_.,:/!@+*%-]+" s != null
    then s
    else ''"${lib.replaceStrings ["\\" "\"" "$" "?" "\n" "\r" "\t"] ["\\\\" "\\\"" "\\$" "\\?" "\\n" "\\r" "\\t"] s}"'';
  args = props: concatStringsSep " " (lib.mapAttrsToList (n: v: "${n}=${quote v}") props);
  cmdPath = p: "/" + concatStringsSep " " (lib.splitString "/" (lib.removePrefix "/" p));

  line = path: verb: props: concatStringsSep " " (filter (s: s != "") [(cmdPath path) verb props]);
  entryLine = menu: e:
    if e.create
    then line menu.path "add" (args e.properties)
    else if e.identity.by == "find"
    then line menu.path "set" "[ find ${args e.identity.where} ] ${args e.properties}"
    else line menu.path "set" "${quote e.identity.value} ${args e.properties}";
  menuLines = menu:
    if menu ? properties
    then [(line menu.path "set" (args menu.properties))]
    else map (entryLine menu) menu.entries;

  rsc = concatStringsSep "\n" (["# rosform: RouterOS ${schema.routeros}"] ++ lib.concatMap menuLines rendered) + "\n";
in {
  inherit desired rsc;
  json = builtins.toJSON desired;
}
