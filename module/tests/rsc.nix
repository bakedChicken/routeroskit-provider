# Reads a RouterOS script (an /export or a rendered script) into canonical command strings, so two
# scripts can be compared regardless of command order, argument order and quoting:
#   "/ip/address add | address=10.0.0.1/24 interface=ether1"
#   "/interface/wifi set find default-name=wifi1 | name=wlan1"
# Bare item names in set become "find name=<name>", ".role" after "local.address" becomes
# "local.role", and the rosform identity tag ("rosform:<key>") is dropped from comments.
{lib}: let
  inherit (builtins) match split filter isList elemAt head length substring stringLength concatStringsSep;

  argRe = "([^ =]+)=(\"([^\"\\\\]|\\\\.)*\"|[^ ]*)";

  unquote = v:
    if lib.hasPrefix "\"" v
    then
      builtins.replaceStrings ["\\\\" "\\\"" "\\$" "\\?" "\\n" "\\t"] ["\\" "\"" "$" "?" "\n" "\t"]
      (substring 1 (stringLength v - 2) v)
    else v;

  # Arguments as an attrset; ".x" continues the prefix of the last dotted argument.
  parseArgs = s:
    (lib.foldl' (acc: c: let
        raw = elemAt c 0;
        name =
          if lib.hasPrefix "." raw
          then acc.prefix + raw
          else raw;
      in {
        prefix =
          if lib.hasInfix "." name
          then head (lib.splitString "." name)
          else acc.prefix;
        args = acc.args // {${name} = unquote (elemAt c 1);};
      }) {
        prefix = "";
        args = {};
      } (filter isList (split argRe s)))
    .args;

  dropTag = args:
    if args ? comment
    then let
      m = match "rosform:[^ ]+( (.*))?" args.comment;
    in
      if m == null
      then args
      else if elemAt m 1 == null
      then removeAttrs args ["comment"]
      else args // {comment = elemAt m 1;}
    else args;

  render = args: concatStringsSep " " (lib.mapAttrsToList (n: v: "${n}=${v}") args);

  # "set" selectors: "[ find k=v ]", a bare or quoted name, or nothing (a singleton).
  selector = verb: rest:
    if verb != "set"
    then {
      sel = "";
      inherit rest;
    }
    else let
      f =
        if lib.hasPrefix "[ find " rest
        then let
          parts = lib.splitString " ]" (lib.removePrefix "[ find " rest);
        in [(head parts) (lib.removePrefix " " (concatStringsSep " ]" (lib.drop 1 parts)))]
        else null;
      q = match "\"(([^\"\\\\]|\\\\.)*)\" ?(.*)" rest;
      b = match "([^ =\"]+)( (.*))?" rest;
    in
      if f != null
      then {
        sel = "find ${render (parseArgs (head f))}";
        rest = elemAt f 1;
      }
      else if q != null
      then {
        sel = "find name=${unquote "\"${head q}\""}";
        rest = elemAt q 2;
      }
      else if b != null
      then {
        sel = "find name=${head b}";
        rest =
          if elemAt b 2 == null
          then ""
          else elemAt b 2;
      }
      else {
        sel = "";
        inherit rest;
      };

  verbs = ["add" "set" "remove"];

  # One line: { context; command } where command is null for comment and context-only lines.
  step = acc: line: let
    words = lib.splitString " " line;
    isPath = lib.hasPrefix "/" line;
    verbAt = lib.findFirst (i: builtins.elem (elemAt words i) verbs) (length words) (lib.range 0 (length words - 1));
    pathWords = lib.take verbAt words;
    context =
      if isPath
      then "/" + concatStringsSep "/" (map (lib.removePrefix "/") pathWords)
      else acc.context;
    tail =
      if isPath
      then lib.drop (length pathWords) words
      else words;
  in
    if line == "" || lib.hasPrefix "#" line
    then acc
    else if tail == []
    then acc // {inherit context;}
    else let
      verb = head tail;
      s = selector verb (concatStringsSep " " (lib.drop 1 tail));
      cmd = "${context} ${verb}${lib.optionalString (s.sel != "") " ${s.sel}"} | ${render (dropTag (parseArgs s.rest))}";
    in
      acc
      // {
        inherit context;
        commands = acc.commands ++ [cmd];
      };

  pathOf = cmd: head (lib.splitString " " cmd);
in rec {
  # Canonical commands of a script, in script order.
  parse = text:
    (lib.foldl' step {
      context = "";
      commands = [];
    } (map (lib.removeSuffix "\r") (lib.splitString "\n" text)))
    .commands;

  # Commands of a in more copies than in b, and the reverse: { missing; extra; } of b against a.
  diff = a: b: let
    count = l: lib.mapAttrs (_: length) (lib.groupBy (x: x) l);
    ca = count a;
    cb = count b;
    over = x: y: lib.concatLists (lib.mapAttrsToList (k: n: lib.replicate (n - (y.${k} or 0)) k) (lib.filterAttrs (k: n: n > (y.${k} or 0)) x));
  in {
    missing = over ca cb;
    extra = over cb ca;
  };

  # The commands of the given menus, in script order, per menu.
  sequences = paths: cmds: lib.genAttrs paths (p: filter (c: pathOf c == p) cmds);
}
