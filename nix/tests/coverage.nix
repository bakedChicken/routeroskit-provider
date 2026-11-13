# M4: full coverage of home-router's configuration. CHR (six ports: ether1-ether5 like home-router, ether6 on
# the test network) takes home-router's export as far as CHR can (nix/tests/home-router-chr.rsc); then
#   1. rosform-import writes the router as a module and import blocks,
#   2. the module renders through the bridge to main.tf.json, and tofu plans only imports, then
#      nothing after the apply that imports,
#   3. three changes in the module (firewall rule order, an address, an interface comment) apply
#      and re-plan empty,
#   4. after a CHR reboot the plan is still empty.
{
  pkgs,
  chrImage,
  provider,
  importer,
}: let
  inherit (pkgs) lib;
  system = {
    "x86_64-linux" = "linux_amd64";
    "aarch64-linux" = "linux_arm64";
  };
  mirror = pkgs.linkFarm "rosform-provider-mirror" [
    {
      name = "registry.opentofu.org/bakedchicken/rosform/${provider.version}/${system.${pkgs.stdenv.hostPlatform.system}}/terraform-provider-rosform_v${provider.version}";
      path = "${provider}/bin/terraform-provider-rosform";
    }
  ];
  # The module and the schemas it reads, for evaluating the imported module on the client.
  source = lib.fileset.toSource {
    root = ../..;
    fileset = lib.fileset.unions [../../module ../../schema];
  };
  # Renders /work/router.nix (with the provider block) to main.tf.json.
  render = pkgs.writeText "render.nix" ''
    let
      lib = import ${pkgs.path}/lib;
      rosform = (import ${source}/module {inherit lib;}).lib;
    in
      (rosform.evalRouter {
        schema = ${source}/schema/routeros-7.25.json;
        modules = [/work/router.nix /work/provider.nix];
      }).tofuJson
  '';
in
  import ../chr-test.nix {inherit pkgs chrImage;} {
    name = "coverage";
    ports = 6;
    client = {
      environment.systemPackages = [pkgs.opentofu importer];
      environment.etc."tofurc".text = ''
        provider_installation {
          filesystem_mirror {
            path    = "${mirror}"
            include = ["registry.opentofu.org/bakedchicken/rosform"]
          }
        }
      '';
      virtualisation.memorySize = 2048;
    };
    testScript = ''
      import base64
      import re

      fixture = open("${./home-router-chr.rsc}").read()


      def sh(command):
          return client.succeed("cd /work && " + command)


      def tofu(command, *args):
          return sh("TF_CLI_CONFIG_FILE=/etc/tofurc " + shlex.join(["tofu", command, "-no-color", "-input=false", *args]))


      def put_file(path, text):
          client.succeed(f"echo {base64.b64encode(text.encode()).decode()} | base64 -d > {path}")


      def render():
          sh("nix-instantiate --eval --strict --json ${render} | jq -r . > main.tf.json")


      def plan_summary():
          out = tofu("plan")
          if "No changes." in out:
              return "no changes"
          m = re.search(r"Plan: (.*)\.", out)
          print(out)
          return m.group(1) if m else out


      def assert_empty_plan():
          # -detailed-exitcode: 0 is no changes, 2 is changes.
          status, out = client.execute("cd /work && TF_CLI_CONFIG_FILE=/etc/tofurc tofu plan -no-color -input=false -detailed-exitcode")
          if status != 0:
              print(out)
          t.assertEqual(status, 0)
          t.assertIn("No changes.", out)


      def static(menu):
          return [i for i in chr_rest("GET", menu) if i.get("dynamic") != "true"]


      with subtest("CHR takes home-router's configuration"):
          chr_rest("PUT", "file", {"name": "home-router.rsc", "contents": fixture})
          chr_rest("POST", "import", {"file-name": "home-router.rsc"})
          t.assertEqual(chr_rest("GET", "system/identity")["name"], "MikroTik")
          t.assertEqual(len(static("ip/firewall/filter")), 14)

      with subtest("rosform-import writes the module and import blocks"):
          client.succeed("mkdir -p /work")
          put_file("/work/password", CHR_PASSWORD)
          put_file("/work/provider.nix", f'{{rosform.provider = {{url = "http://{CHR_ADDRESS}"; username = "{CHR_USER}"; password_file = "/work/password";}};}}')
          print(sh(f"rosform-import -url http://{CHR_ADDRESS} -username {CHR_USER} -password-file /work/password -nix router.nix -imports imports.tf.json"))
          print(sh("cat router.nix"))
          imports = json.loads(sh("cat imports.tf.json"))["import"]
          t.assertGreater(len(imports), 100)

      with subtest("the imported module plans only imports"):
          render()
          tofu("init")
          t.assertEqual(plan_summary(), f"{len(imports)} to import, 0 to add, 0 to change, 0 to destroy")
          tofu("apply", "-auto-approve")
          assert_empty_plan()

      with subtest("three changes in the module apply and re-plan empty"):
          model = sh("cat router.nix")
          # The first two input rules swap places.
          start = model.index("  ip.firewall.filter = [\n") + len("  ip.firewall.filter = [\n")
          first = model.index("    }\n", start) + 6
          second = model.index("    }\n", first) + 6
          model = model[:start] + model[first:second] + model[start:first] + model[second:]
          old = 'address = "172.16.22.1/24";\n    interface = "vlan22";\n    network = "172.16.22.0";'
          t.assertIn(old, model)
          model = model.replace(old, 'address = "172.16.23.1/24";\n    interface = "vlan22";\n    network = "172.16.23.0";')
          t.assertIn('comment = "Primary Network";', model)
          model = model.replace('comment = "Primary Network";', 'comment = "Primary network, changed";')
          put_file("/work/router.nix", model)
          render()
          ids = [r[".id"] for r in static("ip/firewall/filter")]
          t.assertEqual(plan_summary(), "0 to add, 3 to change, 0 to destroy")
          tofu("apply", "-auto-approve")
          filt = static("ip/firewall/filter")
          t.assertEqual([r[".id"] for r in filt], [ids[1], ids[0]] + ids[2:])
          t.assertEqual(filt[0]["comment"], "defconf: drop invalid")
          t.assertEqual([a["address"] for a in static("ip/address") if a["interface"] == "vlan22"], ["172.16.23.1/24"])
          t.assertEqual([v["comment"] for v in static("interface/vlan") if v["name"] == "vlan20"], ["Primary network, changed"])
          assert_empty_plan()

      with subtest("after a reboot the plan is still empty"):
          client.execute(f"curl --silent --max-time 10 --user {CHR_USER}:{CHR_PASSWORD} --request POST --header 'Content-Type: application/json' --data '{{}}' {CHR_URL}/system/reboot")
          client.wait_until_fails(f"curl --silent --fail --max-time 5 --user {CHR_USER}:{CHR_PASSWORD} {CHR_URL}/system/resource", timeout=timedelta(minutes=2))
          # --max-time: while RouterOS shuts down it may accept a connection and never answer.
          client.wait_until_succeeds(
              f"curl --silent --fail --max-time 10 --user {CHR_USER}:{CHR_PASSWORD} {CHR_URL}/system/resource",
              timeout=timedelta(minutes=5),
          )
          print(chr_rest("GET", "system/resource")["uptime"])
          assert_empty_plan()
    '';
  }
