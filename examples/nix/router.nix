# One router with the rosform module: the same configuration as ../opentofu/main.tf.
# Option paths are the RouterOS menu paths (module/README.org); values are checked against the
# schema when the flake evaluates.
{rosform, ...}: {
  rosform.provider = {
    url = "https://192.168.88.1";
    username = "admin";
    password_file = "/run/secrets/router";
    insecure = true;
  };

  system.identity.name = "edge-1";

  interface.bridge.bridge-lan.comment = "LAN";
  interface.bridge.port = [
    {
      bridge = "bridge-lan";
      interface = "ether2";
    }
    {
      bridge = "bridge-lan";
      interface = "ether3";
    }
  ];

  ip.address.lan = {
    address = "192.168.88.1/24";
    interface = "bridge-lan";
  };

  # A built-in item: set, never added or removed.
  ip.service.telnet.disabled = true;

  # A property with no value at all (an export's !dhcp-options).
  ip.dhcp-client.wan = {
    interface = "ether1";
    dhcp-options = rosform.unset;
  };

  ip.firewall.filter = [
    {
      chain = "input";
      action = "accept";
      connection-state = ["established" "related" "untracked"];
      comment = "established";
    }
    {
      chain = "input";
      action = "drop";
      connection-state = "invalid";
      comment = "invalid";
    }
    {
      chain = "input";
      action = "accept";
      protocol = "icmp";
      comment = "icmp";
    }
    {
      chain = "input";
      action = "accept";
      in-interface = "bridge-lan";
      comment = "from LAN";
    }
    {
      chain = "input";
      action = "drop";
      comment = "everything else";
    }
  ];
}
