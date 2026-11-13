# A minimal OpenTofu configuration for one router: identity, a LAN bridge with an address, a
# built-in item adopted with find, and the input firewall as one ordered table.
# docs/getting-started-opentofu.org walks through it.

terraform {
  required_providers {
    rosform = {
      source  = "bakedchicken/rosform"
      version = "~> 0.1"
    }
  }
}

variable "router_url" {
  type    = string
  default = "https://192.168.88.1"
}

provider "rosform" {
  url           = var.router_url
  username      = "admin"
  password_file = "/run/secrets/router" # or ROSFORM_PASSWORD
  insecure      = true                  # the router's self-signed certificate
}

resource "rosform_system_identity" "this" {
  name = "edge-1"
}

resource "rosform_interface_bridge" "lan" {
  name    = "bridge-lan"
  comment = "LAN"
}

resource "rosform_interface_bridge_port" "this" {
  rules = [
    { bridge = rosform_interface_bridge.lan.name, interface = "ether2" },
    { bridge = rosform_interface_bridge.lan.name, interface = "ether3" },
  ]
}

resource "rosform_ip_address" "lan" {
  address   = "192.168.88.1/24"
  interface = rosform_interface_bridge.lan.name
}

# A built-in item: set, never added or removed.
resource "rosform_ip_service" "telnet" {
  name     = "telnet"
  disabled = true
}

resource "rosform_ip_firewall_filter" "this" {
  rules = [
    { chain = "input", action = "accept", connection_state = "established,related,untracked", comment = "established" },
    { chain = "input", action = "drop", connection_state = "invalid", comment = "invalid" },
    { chain = "input", action = "accept", protocol = "icmp", comment = "icmp" },
    { chain = "input", action = "accept", in_interface = rosform_interface_bridge.lan.name, comment = "from LAN" },
    { chain = "input", action = "drop", comment = "everything else" },
  ]
}
