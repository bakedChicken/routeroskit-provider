{
  pkgs ? null,
  lib ? pkgs.lib,
}: let
  tests = import ./tests {inherit lib;};

  failing =
    lib.filterAttrs (
      _: t:
        if t ? expectedError
        then (builtins.tryEval (builtins.deepSeq t.expr t.expr)).success
        else t.expr != t.expected
    )
    tests;
in
  {
    lib = import ./lib.nix {inherit lib;};
    inherit tests;
  }
  // lib.optionalAttrs (pkgs != null) {
    check =
      if failing == {}
      then pkgs.runCommand "rosform-module-tests" {} "echo ${toString (builtins.length (builtins.attrNames tests))} tests passed > $out"
      else throw "rosform module tests failed: ${builtins.concatStringsSep ", " (builtins.attrNames failing)}";
  }
