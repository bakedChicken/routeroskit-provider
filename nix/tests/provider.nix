# M3: the provider against CHR through OpenTofu. The client node has tofu and the provider in a
# filesystem mirror; the test applies identity, two addresses and three firewall filter rules,
# checks the router over REST, expects empty re-plans, reorders the rules, removes and adds an
# address and a rule again outside tofu (new ids) and expects an empty plan, imports an address
# made outside tofu, and destroys.
{
  pkgs,
  chrImage,
  provider,
}: let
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
in
  import ../chr-test.nix {inherit pkgs chrImage;} {
    name = "provider";
    client = {
      environment.systemPackages = [pkgs.opentofu];
      environment.etc."tofurc".text = ''
        provider_installation {
          filesystem_mirror {
            path    = "${mirror}"
            include = ["registry.opentofu.org/bakedchicken/rosform"]
          }
        }
      '';
    };
    testScript = ''
      import re


      def tofu(command, *args):
          """Run tofu in /work with the provider mirror; returns its output."""
          return client.succeed(
              "cd /work && TF_CLI_CONFIG_FILE=/etc/tofurc "
              + shlex.join(["tofu", command, "-no-color", "-input=false", *args])
          )


      def write_config(resources):
          config = {
              "terraform": {"required_providers": {"rosform": {"source": "bakedchicken/rosform"}}},
              "provider": {"rosform": {"url": f"http://{CHR_ADDRESS}", "username": CHR_USER, "password": CHR_PASSWORD}},
              "resource": resources,
          }
          client.succeed("mkdir -p /work && echo " + shlex.quote(json.dumps(config, indent=1)) + " > /work/main.tf.json")


      def assert_empty_plan():
          # -detailed-exitcode: 0 is no changes, 2 is changes (client.succeed fails on it).
          out = tofu("plan", "-detailed-exitcode")
          t.assertIn("No changes.", out)


      def static_filter():
          return [r for r in chr_rest("GET", "ip/firewall/filter") if r.get("dynamic") != "true"]


      def m3_addresses():
          return {a["comment"]: a for a in chr_rest("GET", "ip/address") if a.get("comment", "").startswith("m3-")}


      rules = {
          "est": {"chain": "forward", "action": "accept", "connection_state": "established,related", "comment": "est"},
          "invalid": {"chain": "forward", "action": "drop", "connection_state": "invalid", "comment": "invalid"},
          "ssh": {"chain": "forward", "action": "accept", "protocol": "tcp", "dst_port": "22", "comment": "ssh"},
      }
      addresses = {
          "a": {"comment": "m3-a", "address": "10.10.0.1/24", "interface": "ether1"},
          "b": {"comment": "m3-b", "address": "10.10.1.1/24", "interface": "ether1"},
      }


      policies = [
          {"action": "none", "dst_address": "10.3.0.0/16", "src_address": "10.2.0.0/16", "comment": "p2"},
          {"find": {"default": "true"}, "dst_address": "192.0.2.10/8", "src_address": "192.0.2.10/8"},
      ]


      peer = {"interface": "wg1", "public_key": "v/oIzPyFm1FPHrqhytZgsKjU7mUToQHLrW+Tb5e601M=", "allowed_address": "10.6.0.2/32", "endpoint_address": "192.0.2.9", "endpoint_port": "13231"}


      def unset_state():
          client = [c for c in chr_rest("GET", "ip/dhcp-client") if c.get("name") == "c9"]
          peers = static("interface/wireguard/peers")
          return [("dhcp-options" in c) for c in client], [("client-listen-port" in p) for p in peers]


      def static(menu):
          return [i for i in chr_rest("GET", menu) if i.get("dynamic") != "true"]


      def resources(order, extra_addresses={}):
          return {
              "rosform_system_identity": {"this": {"name": "rosform-m3"}},
              "rosform_ip_address": {**addresses, **extra_addresses},
              "rosform_ip_firewall_filter": {"this": {"rules": [rules[n] for n in order]}},
              # An ordered menu with its built-in template, set in place and kept last.
              "rosform_ip_ipsec_policy": {"this": {"rules": policies}},
              # Properties that must have no value: dhcp-options has a default to unset,
              # client-listen-port has none after add.
              "rosform_ip_dhcp_client": {"c9": {"name": "c9", "interface": "ether1", "disabled": True, "unset": ["dhcp-options"]}},
              "rosform_interface_wireguard": {"wg1": {"name": "wg1", "listen_port": "13231"}},
              "rosform_interface_wireguard_peers": {"this": {
                  "rules": [{**peer, "unset": ["client-listen-port"]}],
                  "depends_on": ["rosform_interface_wireguard.wg1"],
              }},
              # A fixed menu keyed by interface, not name.
              "rosform_queue_interface": {"ether1": {"interface": "ether1", "queue": "ethernet-default"}},
          }


      with subtest("apply identity, two addresses and three filter rules"):
          write_config(resources(["est", "invalid", "ssh"]))
          tofu("init")
          tofu("apply", "-auto-approve")
          t.assertEqual(chr_rest("GET", "system/identity")["name"], "rosform-m3")
          got = m3_addresses()
          t.assertEqual(sorted(got), ["m3-a", "m3-b"])
          t.assertEqual(got["m3-a"]["address"], "10.10.0.1/24")
          t.assertEqual(got["m3-b"]["interface"], "ether1")
          filt = static_filter()
          t.assertEqual([r.get("comment") for r in filt], ["est", "invalid", "ssh"])
          t.assertEqual(filt[2]["dst-port"], "22")
          t.assertEqual(filt[1]["action"], "drop")
          queues = {q["interface"]: q["queue"] for q in chr_rest("GET", "queue/interface")}
          t.assertEqual(queues["ether1"], "ethernet-default")
          pol = chr_rest("GET", "ip/ipsec/policy")
          t.assertEqual([(p.get("comment"), p.get("default")) for p in pol], [("p2", None), (None, "true")])
          t.assertEqual(pol[1]["dst-address"], "192.0.2.10/8")

      with subtest("re-plan is empty"):
          assert_empty_plan()

      with subtest("reorder the rules"):
          ids_before = {r["comment"]: r[".id"] for r in static_filter()}
          write_config(resources(["ssh", "est", "invalid"]))
          tofu("apply", "-auto-approve")
          filt = static_filter()
          t.assertEqual([r.get("comment") for r in filt], ["ssh", "est", "invalid"])
          # Moved, not re-created.
          t.assertEqual({r["comment"]: r[".id"] for r in filt}, ids_before)
          assert_empty_plan()

      with subtest("unset properties are unset, kept unset and imported"):
          t.assertEqual(unset_state(), ([False], [False]))
          # Set outside tofu: the plan unsets them again.
          client9 = [c for c in chr_rest("GET", "ip/dhcp-client") if c.get("name") == "c9"][0]
          chr_rest("PATCH", "ip/dhcp-client/" + client9[".id"], {"dhcp-options": "hostname"})
          peer_id = static("interface/wireguard/peers")[0][".id"]
          chr_rest("PATCH", "interface/wireguard/peers/" + peer_id, {"client-listen-port": "1234"})
          t.assertEqual(unset_state(), ([True], [True]))
          out = tofu("plan")
          print(out)
          t.assertIn("0 to add, 2 to change, 0 to destroy", out)
          tofu("apply", "-auto-approve")
          t.assertEqual(unset_state(), ([False], [False]))
          assert_empty_plan()
          # Imported with the unset properties in the import ids: the plan is empty.
          for name in ["rosform_ip_dhcp_client.c9", "rosform_interface_wireguard_peers.this"]:
              client.succeed(f"cd /work && TF_CLI_CONFIG_FILE=/etc/tofurc tofu state rm {name}")
          tofu("import", "rosform_ip_dhcp_client.c9", json.dumps({"name": "c9", "unset": ["dhcp-options"]}))
          tofu("import", "rosform_interface_wireguard_peers.this",
               json.dumps({"path": "/interface/wireguard/peers", "rules": {peer_id: {"unset": ["client-listen-port"]}}}))
          assert_empty_plan()

      with subtest("an ordered menu with a built-in item imports to an empty plan"):
          template = chr_rest("GET", "ip/ipsec/policy")[1][".id"]
          client.succeed("cd /work && TF_CLI_CONFIG_FILE=/etc/tofurc tofu state rm rosform_ip_ipsec_policy.this")
          tofu("import", "rosform_ip_ipsec_policy.this", json.dumps({"path": "/ip/ipsec/policy", "rules": {template: {"find": {"default": "true"}}}}))
          assert_empty_plan()

      with subtest("items removed and added again outside tofu are found by their values"):
          # New .ids for the same values, as after an export, reset and import: refresh finds the
          # address and the rule by the values recorded at the last apply.
          old = m3_addresses()["m3-a"]
          chr_rest("DELETE", "ip/address/" + old[".id"])
          new = chr_rest("PUT", "ip/address", {k: old[k] for k in ("address", "interface", "comment")})
          t.assertNotEqual(new[".id"], old[".id"])
          filt = static_filter()
          est = filt[1]
          t.assertEqual(est["comment"], "est")
          chr_rest("DELETE", "ip/firewall/filter/" + est[".id"])
          added = chr_rest("PUT", "ip/firewall/filter", {
              **{k.replace("_", "-"): v for k, v in rules["est"].items()}, "place-before": filt[2][".id"],
          })
          filt = static_filter()
          t.assertEqual([r.get("comment") for r in filt], ["ssh", "est", "invalid"])
          t.assertNotEqual(added[".id"], est[".id"])
          assert_empty_plan()
          # The next apply works on the new items: nothing is added or removed.
          tofu("apply", "-auto-approve")
          t.assertEqual(m3_addresses()["m3-a"][".id"], new[".id"])
          t.assertEqual([r[".id"] for r in static_filter()], [r[".id"] for r in filt])

      with subtest("an update plans only the changed attribute"):
          # Read-only attributes (actual_interface, invalid, ...) keep their values in the plan:
          # a comment changes nothing else.
          addresses["a"]["comment"] = "m3-a, changed"
          write_config(resources(["ssh", "est", "invalid"]))
          out = tofu("plan")
          print(out)
          t.assertIn("0 to add, 1 to change, 0 to destroy", out)
          t.assertNotIn("known after apply", out)
          changed = re.findall(r"^\s+~ (\w+)\s+=", out, re.MULTILINE)
          t.assertEqual(changed, ["comment"])
          tofu("apply", "-auto-approve")
          t.assertEqual(sorted(m3_addresses()), ["m3-a, changed", "m3-b"])
          assert_empty_plan()

      with subtest("import an address made outside tofu"):
          chr_rest("PUT", "ip/address", {"address": "10.10.2.1/24", "interface": "ether1", "comment": "m3-imported"})
          imported = {"imported": {"comment": "m3-imported", "address": "10.10.2.1/24", "interface": "ether1"}}
          write_config(resources(["ssh", "est", "invalid"], imported))
          tofu("import", "rosform_ip_address.imported", json.dumps({"comment": "m3-imported"}))
          assert_empty_plan()

      with subtest("destroy"):
          tofu("destroy", "-auto-approve")
          t.assertEqual(m3_addresses(), {})
          t.assertEqual(static_filter(), [])
          t.assertEqual([c for c in chr_rest("GET", "ip/dhcp-client") if c.get("name") == "c9"], [])
          t.assertEqual(static("interface/wireguard/peers"), [])
          # Built-in items stay, set as they were.
          pol = chr_rest("GET", "ip/ipsec/policy")
          t.assertEqual([(p.get("default"), p["dst-address"]) for p in pol], [("true", "192.0.2.10/8")])
          # Fixed items stay as they are, like singletons.
          t.assertEqual({q["interface"]: q["queue"] for q in chr_rest("GET", "queue/interface")}["ether1"], "ethernet-default")
          # A singleton cannot be removed: destroy leaves the identity as it is.
          t.assertEqual(chr_rest("GET", "system/identity")["name"], "rosform-m3")
    '';
  }
