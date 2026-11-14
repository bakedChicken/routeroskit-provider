{lib}: let
  inherit (builtins) match split filter isList elemAt head length substring stringLength concatStringsSep;

  argRe = "([^ =]+)=(\"([^\"\\\\]|\\\\.)*\"|[^ ]*)";

  unquote = v:
    if lib.hasPrefix "\"" v
    then
      builtins.replaceStrings ["\\\\" "\\\"" "\\$" "\\?" "\\n" "\\t"] ["\\" "\"" "$" "?" "\n" "\t"]
      (substring 1 (stringLength v - 2) v)
    else v;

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

  render = args: concatStringsSep " " (lib.mapAttrsToList (n: v: "${n}=${v}") args);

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
      cmd = "${context} ${verb}${lib.optionalString (s.sel != "") " ${s.sel}"} | ${render (parseArgs s.rest)}";
    in
      acc
      // {
        inherit context;
        commands = acc.commands ++ [cmd];
      };

  pathOf = cmd: head (lib.splitString " " cmd);
in rec {
  parse = text:
    (lib.foldl' step {
      context = "";
      commands = [];
    } (map (lib.removeSuffix "\r") (lib.splitString "\n" text)))
    .commands;

  diff = a: b: let
    count = l: lib.mapAttrs (_: length) (lib.groupBy (x: x) l);
    ca = count a;
    cb = count b;
    over = x: y: lib.concatLists (lib.mapAttrsToList (k: n: lib.replicate (n - (y.${k} or 0)) k) (lib.filterAttrs (k: n: n > (y.${k} or 0)) x));
  in {
    missing = over ca cb;
    extra = over cb ca;
  };

  sequences = paths: cmds: lib.genAttrs paths (p: filter (c: pathOf c == p) cmds);
}
