package importer

import (
	"reflect"
	"testing"
)

func TestParseExport(t *testing.T) {
	menus := map[string]bool{"/ip/address": true, "/ip/service": true, "/interface/wifi": true, "/system/identity": true, "/routing/bgp/connection": true, "/ip": true}
	text := "# 2026 by RouterOS 7.25\r\n" +
		"/ip address add address=192.0.2.1/24 comment=\"a \\\"b\\\" \\C3\\A4\" interface=ether1\r\n" +
		"/ip service set telnet disabled=yes\r\n" +
		"/interface wifi set [ find default-name=wifi1 ] channel.frequency=5180 .secondary-frequency=5500 name=w1\r\n" +
		"/system identity set name=r1\r\n" +
		"/routing bgp connection add local.address=192.0.2.1 .role=ibgp name=b\r\n" +
		"/ip address remove 0\r\n" +
		"/nope add x=1\r\n"
	cmds, problems := parseExport(text, func(p string) bool { return menus[p] })
	if len(problems) != 2 {
		t.Errorf("problems: %v", problems)
	}
	want := []command{
		{Line: 2, Path: "/ip/address", Verb: "add", Args: []arg{{"address", "192.0.2.1/24"}, {"comment", "a \"b\" ä"}, {"interface", "ether1"}}},
		{Line: 3, Path: "/ip/service", Verb: "set", Name: "telnet", Args: []arg{{"disabled", "yes"}}},
		{Line: 4, Path: "/interface/wifi", Verb: "set", Find: []arg{{"default-name", "wifi1"}}, Args: []arg{{"channel.frequency", "5180"}, {"channel.secondary-frequency", "5500"}, {"name", "w1"}}},
		{Line: 5, Path: "/system/identity", Verb: "set", Args: []arg{{"name", "r1"}}},
		{Line: 6, Path: "/routing/bgp/connection", Verb: "add", Args: []arg{{"local.address", "192.0.2.1"}, {"local.role", "ibgp"}, {"name", "b"}}},
	}
	if !reflect.DeepEqual(cmds, want) {
		t.Errorf("got  %+v\nwant %+v", cmds, want)
	}
}

func TestResourceName(t *testing.T) {
	for in, want := range map[string]string{"vlan20": "vlan20", "LAN:bridge": "LAN_bridge", "1": "_1", "_x": "_x", "a-b": "a-b"} {
		if got := resourceName(in); got != want {
			t.Errorf("resourceName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNixString(t *testing.T) {
	if got := nixString("a\"b\\c${d}$e\n"); got != `"a\"b\\c\${d}$e\n"` {
		t.Errorf("nixString = %s", got)
	}
	if nixName("vlan-id") != "vlan-id" || nixName("configuration.mode") != `"configuration.mode"` || nixName("in") != `"in"` {
		t.Error("nixName")
	}
}

// RouterOS writes a command after a warning comment as a menu line and a command without path.
func TestParseExportMenuLine(t *testing.T) {
	text := "/ipv6 nd\r\n# automatic dns option advertising is not started\r\nadd advertise-dns=self interface=vlan20 !mtu\r\n"
	cmds, problems := parseExport(text, func(p string) bool { return p == "/ipv6/nd" || p == "/ipv6" })
	want := []command{{Line: 3, Path: "/ipv6/nd", Verb: "add", Args: []arg{{"advertise-dns", "self"}, {"interface", "vlan20"}}, Unset: []string{"mtu"}}}
	if !reflect.DeepEqual(cmds, want) || len(problems) != 0 {
		t.Errorf("got %+v, problems %v", cmds, problems)
	}
}
