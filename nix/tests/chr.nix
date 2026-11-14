{
  pkgs,
  chrImage,
}:
import ../chr-test.nix {inherit pkgs chrImage;} {
  name = "chr";
  testScript = ''
    with subtest("set and read back the identity over REST"):
        chr_rest("POST", "system/identity/set", {"name": "rosform-test"})
        identity = chr_rest("GET", "system/identity")
        t.assertEqual(identity["name"], "rosform-test")
  '';
}
