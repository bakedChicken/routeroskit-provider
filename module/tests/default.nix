# Tests of the rosform Nix module, in nix-unit's format: { testName = { expr; expected; } or
# { expr; expectedError.msg; }; }. Run with nix-unit, or through ../default.nix's check, which
# evaluates the same tests without nix-unit (error messages are then not matched).
{lib}: let
  rosform = import ../lib.nix {inherit lib;};
  rsc = import ./rsc.nix {inherit lib;};
  schemaFile = ../../schema/routeros-7.25.json;
  schema = rosform.readSchema schemaFile;
  eval = modules:
    rosform.evalRouter {
      inherit schema modules;
    };

  home = eval [./home-router.nix];
  reference = rsc.parse (builtins.readFile ./home-router.export.rsc);
  rendered = rsc.parse home.rsc;
  orderedPaths = map (m: m.path) (builtins.filter (m: m.ordered or false) schema.menus);

  # Rendering a configuration with one bad definition must fail.
  fails = config: {
    expr = (eval [config]).rsc;
    expectedError.type = "ThrownError";
  };
  failsWith = msg: config: fails config // {expectedError.msg = msg;};

  # Definitions for the determinism test: one more module next to home-router's.
  extra = {
    ip.address.lab = {
      address = "192.0.2.1/24";
      interface = "ether2";
    };
    interface.list.member."LAB:ether2" = {
      interface = "ether2";
      list = "LAN";
    };
    system.note.note = "managed by rosform";
  };
in {
  # (a) home-router's model renders the commands of home-router's export.
  testHomeRouterMatchesExport = {
    expr = rsc.diff reference rendered;
    expected = {
      missing = [];
      extra = [];
    };
  };
  testHomeRouterKeepsRuleOrder = {
    expr = rsc.sequences orderedPaths rendered;
    expected = rsc.sequences orderedPaths reference;
  };
  testHomeRouterScriptIsGolden = {
    expr = home.rsc;
    expected = builtins.readFile ./home-router.rsc;
  };
  testHomeRouterDocumentIsGolden = {
    expr = home.desired;
    expected = builtins.fromJSON (builtins.readFile ./home-router.json);
  };
  testJsonIsTheDocument = {
    expr = builtins.fromJSON home.json;
    expected = home.desired;
  };

  # (c) Rendering does not depend on the order of modules and definitions.
  testDeterministicScript = {
    expr = (eval [./home-router.nix extra]).rsc;
    expected = (eval [extra ./home-router.nix]).rsc;
  };
  testDeterministicDocument = {
    expr = (eval [./home-router.nix extra]).json;
    expected = (eval [extra ./home-router.nix]).json;
  };

  # Identity: names for named menus, values for the others, positions for ordered menus.
  testIdentityByName = {
    expr = (builtins.head (builtins.filter (m: m.path == "/interface/vlan") home.desired.menus)).entries;
    expected = [
      {
        key = "vlan20";
        identity = {
          by = "name";
          value = "vlan20";
        };
        create = true;
        properties = {
          name = "vlan20";
          comment = "Primary Network";
          interface = "bridge";
          vlan-id = "20";
        };
      }
      {
        key = "vlan22";
        identity = {
          by = "name";
          value = "vlan22";
        };
        create = true;
        properties = {
          name = "vlan22";
          comment = "IoT Network";
          interface = "bridge";
          vlan-id = "22";
        };
      }
    ];
  };
  testIdentityByValues = {
    expr =
      (eval [
        {
          ip.address.lan = {
            address = "172.16.20.1/24";
            interface = "vlan20";
            comment = "Primary LAN";
          };
          ip.address.wan = {
            address = "198.51.100.2/30";
            interface = "ether1";
          };
        }
      ])
      .rsc;
    expected = ''
      # rosform: RouterOS 7.25
      /ip address add address=172.16.20.1/24 comment="Primary LAN" interface=vlan20
      /ip address add address=198.51.100.2/30 interface=ether1
    '';
  };
  testIdentityOfExistingItems = {
    expr =
      (eval [
        {
          interface.ethernet.ether1 = {
            find.default-name = "ether1";
            name = "wan";
          };
          ip.service.telnet.disabled = true;
          ip.firewall.filter = [
            {
              chain = "input";
              action = "accept";
              protocol = "icmp";
            }
          ];
        }
      ])
      .desired
      .menus;
    expected = [
      {
        path = "/ip/service";
        kind = "fixed";
        ordered = false;
        entries = [
          {
            key = "telnet";
            identity = {
              by = "name";
              value = "telnet";
            };
            create = false;
            properties.disabled = "yes";
          }
        ];
      }
      {
        path = "/interface/ethernet";
        kind = "fixed";
        ordered = false;
        entries = [
          {
            key = "ether1";
            identity = {
              by = "find";
              where.default-name = "ether1";
            };
            create = false;
            properties.name = "wan";
          }
        ];
      }
      {
        path = "/ip/firewall/filter";
        kind = "list";
        ordered = true;
        entries = [
          {
            identity = {
              by = "position";
              value = 0;
            };
            create = true;
            properties = {
              action = "accept";
              chain = "input";
              protocol = "icmp";
            };
          }
        ];
      }
    ];
  };
  testAddsAfterTheirReferences = {
    expr =
      (eval [
        {
          interface.list.A.include = "Z";
          interface.list.Z = {};
        }
      ])
      .rsc;
    expected = ''
      # rosform: RouterOS 7.25
      /interface list add name=Z
      /interface list add include=Z name=A
    '';
  };
  testQuoting = {
    expr =
      (eval [
        {
          system.identity.name = "a \"b\" $c";
          ip.dns.static = [
            {
              name = "x";
              address = "192.0.2.1";
              comment = "";
            }
          ];
        }
      ])
      .rsc;
    expected = ''
      # rosform: RouterOS 7.25
      /ip dns static add address=192.0.2.1 comment="" name=x
      /system identity set name="a \"b\" \$c"
    '';
  };
  testRawValue = {
    expr =
      (eval [
        ({rosform, ...}: {
          interface.lte.lte1 = {
            find.default-name = "lte1";
            band = rosform.raw "";
          };
        })
      ])
      .rsc;
    expected = ''
      # rosform: RouterOS 7.25
      /interface lte set [ find default-name=lte1 ] band=""
    '';
  };
  testGoodValues = {
    expr =
      (eval [
        {
          ip.firewall.filter = [
            {
              chain = "forward";
              action = "drop";
              dst-port = ["80" "443" "8000-8100"];
              protocol = "!tcp";
              src-address = "192.0.2.10/8";
              dst-address = "192.0.2.1-192.0.2.9";
              connection-state = ["established" "related"];
            }
          ];
          ipv6.address.lo = {
            address = "::ffff:192.0.2.1/128";
            interface = "lo";
          };
          interface.bridge.br.admin-mac = "02:00:00:00:00:01";
          ip.dhcp-server.d.lease-time = "1d02:00:00";
        }
      ])
      .rsc;
    expected = ''
      # rosform: RouterOS 7.25
      /interface bridge add admin-mac=02:00:00:00:00:01 name=br
      /ip dhcp-server add lease-time=1d02:00:00 name=d
      /ip firewall filter add action=drop chain=forward connection-state=established,related dst-address=192.0.2.1-192.0.2.9 dst-port=80,443,8000-8100 protocol=!tcp src-address=192.0.2.10/8
      /ipv6 address add address=::ffff:192.0.2.1/128 interface=lo
    '';
  };

  # (b) Bad values fail evaluation with the option and the expected type in the message.
  testBadIPv4 = failsWith "ip\\.address\\.lan\\.address.*is not of type.*RouterOS ipv4" {
    ip.address.lan = {
      address = "172.16.20.300/24";
      interface = "vlan20";
    };
  };
  testBadIPv4Prefix = fails {ip.address.lan.address = "172.16.20.1/33";};
  testBadIPv6 = failsWith "is not of type.*RouterOS ipv6-prefix" {
    ipv6.firewall.address-list.x = {
      address = "fd71::1::2/64";
      list = "l";
    };
  };
  testBadMac = failsWith "admin-mac.*is not of type.*RouterOS mac" {interface.bridge.br.admin-mac = "02:00:00:00:00";};
  testUnknownEnum = failsWith "action.*is not of type.*one of accept" {
    ip.firewall.filter = [
      {
        chain = "input";
        action = "dropp";
      }
    ];
  };
  testIntAboveRange = failsWith "vlan-id.*is not of type.*RouterOS int 1\\.\\.4094" {interface.vlan.v.vlan-id = 4095;};
  testIntBelowRange = fails {interface.vlan.v.vlan-id = 0;};
  testPortRangeOutOfRange = fails {ip.firewall.filter = [{dst-port = "80-70000";}];};
  testBadDuration = failsWith "lease-time.*is not of type.*RouterOS duration" {ip.dhcp-server.d.lease-time = "ten minutes";};
  testBoolIsNotString = fails {ip.dns.allow-remote-requests = "maybe";};
  testListWhereOneValue = fails {interface.vlan.v.vlan-id = [10 20];};
  testUnknownProperty = failsWith "option .*ip\\.address\\.lan\\.adress' does not exist" {ip.address.lan.adress = "192.0.2.1/24";};
  testReadOnlyProperty = failsWith "running' does not exist" {interface.bridge.br.running = true;};
  testCreateOnlyOnSet = failsWith "property .* cannot be given to set" {
    user.ssh-keys.k = {
      find.user = "admin";
      key = "ssh-ed25519 AAAA";
    };
  };
  testFindUnknownProperty = failsWith "find uses colour" {
    interface.ethernet.e = {
      find.colour = "red";
      name = "x";
    };
  };
  testDuplicateNames = failsWith "two entries have the name x" {
    interface.list.a.name = "x";
    interface.list.b.name = "x";
  };
  # The key of an entry of a menu without names is only a label: any string, never written.
  testValuesKeyIsALabel = {
    expr =
      (builtins.head
        (eval [
          {
            ip.address."my lan" = {
              address = "192.0.2.1/24";
              interface = "ether1";
            };
          }
        ]).desired.menus).entries;
    expected = [
      {
        key = "my lan";
        identity.by = "values";
        create = true;
        properties = {
          address = "192.0.2.1/24";
          interface = "ether1";
        };
      }
    ];
  };
  testIdentityFixedByKey = {
    expr = let
      r = eval [{queue.interface.ether1.queue = "ethernet-default";}];
    in {
      inherit (r) rsc;
      entries = (builtins.head r.desired.menus).entries;
      resource = r.tofu.resource;
    };
    expected = {
      rsc = ''
        # rosform: RouterOS 7.25
        /queue interface set ether1 queue=ethernet-default
      '';
      entries = [
        {
          key = "ether1";
          identity = {
            by = "key";
            property = "interface";
            value = "ether1";
          };
          create = false;
          properties.queue = "ethernet-default";
        }
      ];
      resource.rosform_queue_interface.ether1 = {
        interface = "ether1";
        queue = "ethernet-default";
      };
    };
  };
  # A built-in item of an ordered menu (the template of /ip/ipsec/policy) is a rule with find:
  # set in place, never added, and in the list where it stands among the rules.
  testFindInOrderedMenu = {
    expr = let
      r = eval [
        {
          ip.ipsec.policy = [
            {
              action = "none";
              dst-address = "10.3.0.0/16";
              src-address = "10.2.0.0/16";
            }
            {
              find.default = true;
              dst-address = "192.0.2.10/8";
            }
          ];
        }
      ];
    in {
      inherit (r) rsc;
      identities = map (e: e.identity) (builtins.head r.desired.menus).entries;
      rules = r.tofu.resource.rosform_ip_ipsec_policy.this.rules;
    };
    expected = {
      rsc = ''
        # rosform: RouterOS 7.25
        /ip ipsec policy add action=none dst-address=10.3.0.0/16 src-address=10.2.0.0/16
        /ip ipsec policy set [ find default=yes ] dst-address=192.0.2.10/8
      '';
      identities = [
        {
          by = "position";
          value = 0;
        }
        {
          by = "find";
          where.default = "yes";
        }
      ];
      rules = [
        {
          action = "none";
          dst_address = "10.3.0.0/16";
          src_address = "10.2.0.0/16";
        }
        {
          find.default = "true";
          dst_address = "192.0.2.10/8";
        }
      ];
    };
  };
  # rosform.unset: the property has no value; "!name" in the script, unset in the document and
  # in the provider's resources.
  testUnset = {
    expr = let
      r = eval [
        ({rosform, ...}: {
          ip.dhcp-client.c9 = {
            interface = "ether1";
            dhcp-options = rosform.unset;
          };
          interface.wireguard.peers = [
            {
              interface = "wg1";
              public-key = "k1";
              client-listen-port = rosform.unset;
            }
          ];
          ip.dns.servers = rosform.unset;
        })
      ];
      entriesOf = path: (builtins.head (builtins.filter (m: m.path == path) r.desired.menus)).entries;
    in {
      inherit (r) rsc;
      client = builtins.head (entriesOf "/ip/dhcp-client");
      peer = builtins.head (entriesOf "/interface/wireguard/peers");
      dns = builtins.head (builtins.filter (m: m.path == "/ip/dns") r.desired.menus);
      inherit (r.tofu) resource;
    };
    expected = {
      rsc = ''
        # rosform: RouterOS 7.25
        /interface wireguard peers add !client-listen-port interface=wg1 public-key=k1
        /ip dns set !servers
        /ip dhcp-client add !dhcp-options interface=ether1 name=c9
      '';
      client = {
        key = "c9";
        identity = {
          by = "name";
          value = "c9";
        };
        create = true;
        properties = {
          name = "c9";
          interface = "ether1";
        };
        unset = ["dhcp-options"];
      };
      peer = {
        identity = {
          by = "position";
          value = 0;
        };
        create = true;
        properties = {
          interface = "wg1";
          public-key = "k1";
        };
        unset = ["client-listen-port"];
      };
      dns = {
        path = "/ip/dns";
        kind = "singleton";
        properties = {};
        unset = ["servers"];
      };
      resource = {
        rosform_ip_dhcp_client.c9 = {
          name = "c9";
          interface = "ether1";
          unset = ["dhcp-options"];
        };
        rosform_interface_wireguard_peers.this.rules = [
          {
            interface = "wg1";
            public_key = "k1";
            unset = ["client-listen-port"];
          }
        ];
        rosform_ip_dns.this.unset = ["servers"];
      };
    };
  };
  testReferenceCycle = failsWith "refer to each other in a cycle" {
    interface.list.a.include = "b";
    interface.list.b.include = "a";
  };

  # The bridge: OpenTofu configuration with the provider's resource and attribute names.
  testBridgeProviderBlock = {
    expr =
      (eval [
        {
          rosform.provider = {
            url = "https://192.0.2.1";
            username = "rosform";
            password_file = "/run/secrets/router";
          };
        }
      ])
      .tofu;
    expected = {
      terraform.required_providers.rosform.source = "bakedchicken/rosform";
      provider.rosform = {
        url = "https://192.0.2.1";
        username = "rosform";
        password_file = "/run/secrets/router";
      };
      resource = {};
    };
  };
  testBridgeResources = {
    expr =
      (eval [
        {
          system.identity.name = "r1";
          interface.vlan."vlan.20" = {
            name = "vlan20";
            interface = "bridge";
            vlan-id = 20;
          };
          interface.ethernet.ether1.comment = "uplink";
          interface.wifi.wifi1 = {
            find.default-name = "wifi1";
            name = "wlan1";
            disabled = false;
          };
          ipv6.nd.default = {
            find.default = true;
            advertise-dns = "yes";
          };
          ip.address."1st lan" = {
            address = "192.0.2.1/24";
            interface = "vlan20";
          };
          ip.firewall.filter = [
            {
              chain = "input";
              action = "accept";
              dst-port = [22 80];
              protocol = "tcp";
              log = true;
            }
          ];
        }
      ])
      .tofu
      .resource;
    expected = {
      rosform_system_identity.this.name = "r1";
      rosform_interface_vlan.vlan_20 = {
        name = "vlan20";
        interface = "bridge";
        vlan_id = "20";
      };
      rosform_interface_ethernet.ether1 = {
        name = "ether1";
        comment = "uplink";
      };
      rosform_interface_wifi.wifi1 = {
        find.default-name = "wifi1";
        name = "wlan1";
        disabled = false;
      };
      rosform_ipv6_nd.default = {
        find.default = "true";
        advertise_dns = "yes";
      };
      rosform_ip_address._1st_lan = {
        address = "192.0.2.1/24";
        interface = "vlan20";
      };
      rosform_ip_firewall_filter.this.rules = [
        {
          chain = "input";
          action = "accept";
          dst_port = "22,80";
          protocol = "tcp";
          log = true;
        }
      ];
    };
  };
  testBridgeResourceName = {
    expr = map rosform.resourceName ["vlan20" "LAN:bridge" "1" "_x" "a-b"];
    expected = ["vlan20" "LAN_bridge" "_1" "_x" "a-b"];
  };
  testBridgeSameResourceName = {
    expr =
      (eval [
        {
          ip.address."a b".address = "192.0.2.1/24";
          ip.address."a:b".address = "192.0.2.2/24";
        }
      ])
      .tofuJson;
    expectedError.type = "ThrownError";
    expectedError.msg = "entry keys give the same resource name a_b";
  };

  # rosform-import's module of home-router (internal/importer's TestImportHomeRouter) evaluates, and the
  # bridge makes exactly the resources its import blocks adopt.
  testImportedHomeRouterMatchesImports = let
    tofu = (eval [./home-router.imported.nix]).tofu;
    addresses = lib.concatLists (lib.mapAttrsToList (t: rs: map (n: "${t}.${n}") (builtins.attrNames rs)) tofu.resource);
  in {
    expr = lib.sort (a: b: a < b) addresses;
    expected = lib.sort (a: b: a < b) (map (i: i.to) (builtins.fromJSON (builtins.readFile ./home-router.imports.tf.json)).import);
  };
}
