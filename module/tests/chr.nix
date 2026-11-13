# M5 on CHR: chr-model.nix rendered by the module is imported into a factory CHR 7.25, and the
# router then holds every entry of the desired-state document, found by its identity.
#   nix build --impure --expr '... import ./module/tests/chr.nix { inherit pkgs chrImage; }'
{
  pkgs,
  chrImage,
}: let
  rosform = (import ../. {inherit (pkgs) lib;}).lib;
  router = rosform.evalRouter {
    schema = ../../schema/routeros-7.25.json;
    modules = [./chr-model.nix];
  };
  served = pkgs.writeTextDir "rosform.rsc" router.rsc;
  desired = pkgs.writeText "desired.json" router.json;
in
  import ../../nix/chr-test.nix {inherit pkgs chrImage;} {
    name = "module-apply";
    client = {
      services.nginx = {
        enable = true;
        virtualHosts.default = {
          default = true;
          root = served;
        };
      };
      networking.firewall.allowedTCPPorts = [80];
    };
    testScript = ''
      desired = json.load(open("${desired}"))


      def norm(v):
          """RouterOS prints yes/no as true/false over REST; lists compare as sets."""
          v = {"yes": "true", "no": "false"}.get(v, v)
          return frozenset(v.split(",")) if isinstance(v, str) and "," in v else v


      def differences(where, item, properties, unset=()):
          return [
              f"{where}: {k} is {item.get(k)!r}, want {v!r}"
              for k, v in properties.items()
              if norm(item.get(k)) != norm(v)
          ] + [f"{where}: {k} is {item[k]!r}, want no value" for k in unset if k in item]


      def find(items, identity, properties):
          by = identity["by"]
          if by == "name":
              return [i for i in items if i.get("name") == identity["value"]]
          if by == "key":
              return [i for i in items if i.get(identity["property"]) == identity["value"]]
          if by == "values":
              return [i for i in items if i.get("dynamic") != "true" and all(norm(i.get(k)) == norm(v) for k, v in properties.items())]
          return [i for i in items if all(norm(i.get(k)) == norm(v) for k, v in identity["where"].items())]


      with subtest("the rendered script imports cleanly"):
          client.wait_for_unit("nginx.service")
          address = json.loads(client.succeed("ip -j -4 addr show eth1"))[0]["addr_info"][0]["local"]
          chr_rest("POST", "tool/fetch", {"url": f"http://{address}/rosform.rsc", "dst-path": "rosform.rsc"})
          chr_rest("POST", "import", {"file-name": "rosform.rsc"})

      with subtest("the router holds the desired state"):
          problems = []
          for menu in desired["menus"]:
              path = menu["path"]
              if menu["kind"] == "singleton":
                  problems += differences(path, chr_rest("GET", path[1:]), menu["properties"], menu.get("unset", []))
                  continue
              items = chr_rest("GET", path[1:])
              if menu["ordered"]:
                  # Built-in items count only where an entry selects them with find.
                  finds = [e["identity"]["where"] for e in menu["entries"] if e["identity"]["by"] == "find"]
                  selected = lambda i: any(all(norm(i.get(k)) == norm(v) for k, v in w.items()) for w in finds)
                  builtin = lambda i: i.get("default") == "true" or i.get("builtin") == "true" or "default-name" in i
                  items = [i for i in items if i.get("dynamic") != "true" and (not builtin(i) or selected(i))]
                  if len(items) != len(menu["entries"]):
                      problems.append(f"{path}: {len(items)} items, want {len(menu['entries'])}")
                      continue
                  for n, (item, entry) in enumerate(zip(items, menu["entries"])):
                      problems += differences(f"{path}[{n}]", item, entry["properties"], entry.get("unset", []))
                  continue
              for entry in menu["entries"]:
                  found = find(items, entry["identity"], entry["properties"])
                  if len(found) != 1:
                      problems.append(f"{path} {entry['key']}: {len(found)} items match {entry['identity']}")
                      continue
                  problems += differences(f"{path} {entry['key']}", found[0], entry["properties"], entry.get("unset", []))
          print("\n".join(problems))
          t.assertEqual(problems, [])
    '';
  }
