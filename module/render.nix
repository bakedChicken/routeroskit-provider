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

  # Non-null properties of one entry, rendered, checked against the command that writes them;
  # properties set to unset are not among them (unsetOf).
  checkVerb = m: verb: what: n: let
    p = m.writable.${n};
  in
    if !(elem verb p."in")
    then fail m "${what}: property ${n} cannot be given to ${verb} (it is only in ${concatStringsSep ", " p."in"})"
    else n;
  propsOf = m: verb: what: e:
    lib.mapAttrs (n: v: builtins.seq (checkVerb m verb what n) (types.render v))
    (lib.filterAttrs (n: v: m.writable ? ${n} && v != null && !(types.isUnset v)) e);

  # Names of the properties of one entry set to unset, sorted, as the entry's unset field.
  unsetOf = m: verb: what: e:
    map (checkVerb m verb what) (attrNames (lib.filterAttrs (n: v: m.writable ? ${n} && types.isUnset v) e));
  withUnset = names: lib.optionalAttrs (names != []) {unset = names;};

  # An entry of an ordered menu: a rule added at its position, or a built-in item found by find.
  orderedEntry = m: i: e: let
    what = "entry ${toString (i + 1)}";
    verb =
      if e.find != null
      then "set"
      else "add";
  in
    (
      if e.find != null
      then {
        identity = {
          by = "find";
          where = findOf m what e.find;
        };
        create = false;
      }
      else {
        identity = {
          by = "position";
          value = i;
        };
        create = true;
      }
    )
    // {properties = propsOf m verb what e;}
    // withUnset (unsetOf m verb what e);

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
  in
    {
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
    }
    // withUnset (unsetOf m "set" what e);

  addEntry = m: key: e: let
    what = "entry ${key}";
    props = propsOf m "add" what e;
  in
    if m.named
    then
      {
        inherit key;
        identity = {
          by = "name";
          value = props.name or key;
        };
        create = true;
        properties = {name = key;} // props;
      }
      // withUnset (unsetOf m "add" what e)
    else
      {
        inherit key;
        identity.by = "values";
        create = true;
        properties = props;
      }
      // withUnset (unsetOf m "add" what e);

  renderMenu = m: let
    value = lib.attrByPath m.location null config;
    base = {inherit (m) path kind;};
    entriesOf = v: removeAttrs v (m.childNames ++ ["_module"]);
  in
    if m.kind == "singleton"
    then let
      props = propsOf m "set" "" value;
      unset = unsetOf m "set" "" value;
    in
      if props == {} && unset == []
      then null
      else base // {properties = props;} // withUnset unset
    else if m.ordered or false
    then
      if value == []
      then null
      else
        base
        // {
          ordered = true;
          entries = lib.imap0 (orderedEntry m) value;
        }
    else let
      es = entriesOf value;
      keys = attrNames es;
      sets = map (k: setEntry m k es.${k}) (filter (k: m.kind == "fixed" || es.${k}.find != null) keys);
      adds = map (k: addEntry m k es.${k}) (filter (k: m.kind != "fixed" && es.${k}.find == null) keys);
      all =
        filter (e: !(e.create == false && e.properties == {} && !(e ? unset))) sets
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
  # Arguments sorted by name; an unset property is "!name".
  args = props: unset:
    concatStringsSep " " (map (n:
      if props ? ${n}
      then "${n}=${quote props.${n}}"
      else "!${n}") (lib.sort (a: b: a < b) (attrNames props ++ unset)));
  cmdPath = p: "/" + concatStringsSep " " (lib.splitString "/" (lib.removePrefix "/" p));

  line = path: verb: props: concatStringsSep " " (filter (s: s != "") [(cmdPath path) verb props]);
  entryLine = menu: e: let
    a = args e.properties (e.unset or []);
  in
    if e.create
    then line menu.path "add" a
    else if e.identity.by == "find"
    then line menu.path "set" "[ find ${args e.identity.where []} ] ${a}"
    else line menu.path "set" "${quote e.identity.value} ${a}";
  menuLines = menu:
    if menu ? properties
    then [(line menu.path "set" (args menu.properties (menu.unset or [])))]
    else map (entryLine menu) menu.entries;

  rsc = concatStringsSep "\n" (["# rosform: RouterOS ${schema.routeros}"] ++ lib.concatMap menuLines rendered) + "\n";
in {
  inherit desired rsc;
  json = builtins.toJSON desired;
}
