# Value types for RouterOS properties, built from one schema property (schema/README.org).
#
# A property option accepts a Nix bool, int, string or list (where the property takes several
# values) and checks every atom of it against the schema type. `raw "..."` is the escape hatch for
# values the schema cannot describe: it is accepted by every property and rendered as is. `unset`
# says the property has no value (an export's !name); it too is accepted by every property.
{lib}: let
  inherit (builtins) match elem all any isBool isInt isString isList isAttrs head elemAt length filter;

  matches = re: s: match re s != null;

  octet = "(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])";
  ipv4Re = "${octet}\\.${octet}\\.${octet}\\.${octet}";
  isIPv4 = matches ipv4Re;
  isIPv4Len = matches "(3[0-2]|[12]?[0-9])";
  isIPv6Len = matches "(12[0-8]|1[01][0-9]|[1-9]?[0-9])";
  isHex4 = matches "[0-9a-fA-F]{1,4}";

  # An IPv6 address: at most one "::", hex groups of 1-4 digits, an optional trailing IPv4 address.
  isIPv6 = s: let
    halves = lib.splitString "::" s;
    groups = lib.concatMap (h:
      if h == ""
      then []
      else lib.splitString ":" h)
    halves;
    hasV4 = groups != [] && isIPv4 (lib.last groups);
    hexes =
      if hasV4
      then lib.init groups
      else groups;
    count =
      length hexes
      + (
        if hasV4
        then 2
        else 0
      );
  in
    matches "[0-9a-fA-F:.]+" s
    && length halves <= 2
    && all isHex4 hexes
    && (
      if length halves == 2
      then count <= 7
      else count == 8
    );

  # "addr" or "addr/len"
  withLen = isAddr: isLen: optional: s: let
    m = match "([^/]*)/([0-9]+)" s;
  in
    if m == null
    then optional && isAddr s
    else isAddr (head m) && isLen (elemAt m 1);

  isHostname = matches "([A-Za-z0-9_-]+\\.)*[A-Za-z_][A-Za-z0-9_-]*\\.?";
  isMac = matches "[0-9A-Fa-f]{2}([:.-]?[0-9A-Fa-f]{2}){5}";
  isDuration = s:
    matches "([0-9]+(\\.[0-9]+)?(w|d|h|ms|us|ns|m|s)?)+" s
    || matches "([0-9]+[wd])*[0-9]+:[0-5][0-9]:[0-5][0-9](\\.[0-9]+)?" s;
  isDecimal = matches "-?(0|[1-9][0-9]{0,17})";

  # Words the console accepts besides the typed value: keywords, bare words in the syntax rows
  # ("clamp-to-pmtu", "disabled", "none") and, for typed properties, the completions
  # (protocol names for the int-typed "protocol").
  syntaxWords = prop:
    lib.concatMap (row: let
      t = lib.trim row;
    in
      if lib.hasInfix ":" t || lib.hasInfix "(" t || lib.hasInfix "[" t
      then []
      else filter (matches "[a-z][a-z0-9-]*") (map lib.trim (lib.splitString "|" t)))
    (prop.syntax or []);
  wordsOf = prop:
    lib.unique ((prop.keywords or [])
      ++ syntaxWords prop
      ++ (prop.values or [])
      ++ (
        if elem prop.type ["string" "unknown"]
        then []
        else prop.suggestions or []
      ));

  mentions = prop: words: any (row: any (w: lib.hasInfix w row) words) (prop.syntax or []);

  inRange = prop: n: (!(prop ? min) || n >= prop.min) && (!(prop ? max) || n <= prop.max);
  intAtomOk = prop: s: let
    r = match "(-?[0-9]+)-(-?[0-9]+)" s;
  in
    (isDecimal s && inRange prop (lib.toInt s))
    || (r != null && all (x: isDecimal x && inRange prop (lib.toInt x)) r);

  # Does one atom (a value without "!" and commas) match a schema type?
  typeAtomOk = prop: type: s: let
    names = mentions prop ["Hostname" "DnsName" "Name"] && isHostname s;
  in
    {
      bool = elem s ["yes" "no" "true" "false"];
      enum = elem s (prop.values or []) || any (v: lib.hasPrefix "${v}," s || lib.hasPrefix "${v}:" s) (prop.values or []);
      int = intAtomOk prop s;
      duration = isDuration s;
      # RouterOS reports host addresses with a prefix (/ip/address address) as plain ipv4.
      ipv4 = withLen isIPv4 isIPv4Len true s || names;
      ipv4-prefix = withLen isIPv4 isIPv4Len false s;
      ipv4-range =
        withLen isIPv4 (l: isIPv4Len l || isIPv4 l) true s
        || (let r = match "([^-]+)-([^-]+)" s; in r != null && all isIPv4 r)
        || names;
      ipv6 = withLen isIPv6 isIPv6Len true s || names;
      ipv6-prefix = withLen isIPv6 isIPv6Len true s || names;
      mac = isMac s;
      union = any (t: typeAtomOk prop t s) (prop.types or []);
      string = true;
      unknown = true;
    }
    .${
      type
    }
    or true;

  atomOk = prop: s: let
    v =
      if (prop.negatable or false) && lib.hasPrefix "!" s
      then lib.removePrefix "!" s
      else s;
  in
    elem v (wordsOf prop) || typeAtomOk prop prop.type v;

  # Properties whose string value is a comma-separated list of atoms.
  splits = prop: (prop.multiple or false) || prop.type == "int";
  takesList = prop: (prop.multiple or false) || elem prop.type ["string" "unknown"];

  isRaw = v: isAttrs v && (v._type or null) == "rosform-raw";
  isUnset = v: isAttrs v && (v._type or null) == "rosform-unset";

  checkValue = prop: v:
    if isRaw v || isUnset v
    then true
    else if isBool v
    then elem prop.type ["bool" "unknown"] || elem "yes" (prop.keywords or [])
    else if isInt v
    then
      if prop.type == "int" || (prop.type == "union" && elem "int" (prop.types or []))
      then inRange prop v
      else elem prop.type ["unknown" "string" "duration"]
    else if isString v
    then
      all (atomOk prop) (
        if splits prop
        then lib.splitString "," v
        else [v]
      )
    else if isList v
    then takesList prop && v != [] && all (x: !(isList x) && checkValue prop x) v
    else false;

  describe = prop: let
    t = prop.type;
    range = lib.optionalString (prop ? min) " ${toString prop.min}..${toString prop.max}";
    vals = lib.optionalString (prop ? values) " (one of ${lib.concatStringsSep ", " prop.values})";
    union = lib.optionalString (prop ? types) " of ${lib.concatStringsSep "/" prop.types}";
    words = let
      w = lib.subtractLists (prop.values or []) (wordsOf prop);
    in
      lib.optionalString (w != [] && !(elem t ["string" "unknown"])) ", or ${lib.concatStringsSep ", " (lib.take 8 w)}${lib.optionalString (length w > 8) ", ..."}";
  in
    "RouterOS ${t}${union}${range}${vals}${words}"
    + lib.optionalString (prop.negatable or false) ", may start with !"
    + lib.optionalString (takesList prop) ", or a list";
in {
  inherit isRaw isUnset isIPv4 isIPv6 isHostname isMac isDuration;

  # unset — the property has no value: "!name" in the script, listed in the document's unset.
  unset = {_type = "rosform-unset";};

  # raw "..." — rendered verbatim, never checked.
  raw = value: {
    _type = "rosform-raw";
    inherit value;
  };

  propType = prop:
    lib.mkOptionType {
      name = "routeros-${prop.type}";
      description = describe prop;
      check = checkValue prop;
      merge = lib.options.mergeEqualOption;
    };

  # Value as RouterOS reads it, before console quoting.
  render = let
    go = v:
      if isRaw v
      then v.value
      else if isBool v
      then
        (
          if v
          then "yes"
          else "no"
        )
      else if isInt v
      then toString v
      else if isList v
      then lib.concatMapStringsSep "," go v
      else v;
  in
    go;
}
