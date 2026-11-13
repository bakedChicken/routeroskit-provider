package importer

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/bakedChicken/rosform/internal/client"
)

var update = flag.Bool("update", false, "rewrite the golden files of home-router's import")

// exportRouter serves what a router prints over REST for the items of an export: each add line
// is an item with its arguments, each set [ find ... ] line sets a built-in item with the find
// values, and set lines of singletons are the singleton's values. Yes/no print as true/false.
func exportRouter(t *testing.T, cmds []command) *client.Client {
	t.Helper()
	w, err := newWorld()
	if err != nil {
		t.Fatal(err)
	}
	lists := map[string][]client.Item{}
	singletons := map[string]client.Item{}
	value := func(path, name, v string) string {
		if p, ok := w.byPath[path].schema.Property(name); !ok || p.Type != "bool" {
			return v
		}
		switch v {
		case "yes":
			return "true"
		case "no":
			return "false"
		}
		return v
	}
	n := 0
	for _, c := range cmds {
		if r := w.byPath[c.Path].resource; r != nil && r.Kind == "singleton" {
			it := singletons[c.Path]
			if it == nil {
				it = client.Item{}
				singletons[c.Path] = it
			}
			for _, a := range c.Args {
				it[a.Name] = value(c.Path, a.Name, a.Value)
			}
			continue
		}
		n++
		it := client.Item{".id": fmt.Sprintf("*%X", n), "dynamic": "false"}
		switch {
		case c.Verb == "set" && c.Find == nil:
			key := w.byPath[c.Path].resource.Key
			if key == "" {
				key = "name"
			}
			it[key] = c.Name
		case c.Verb == "set":
			for _, a := range c.Find {
				it[a.Name] = value(c.Path, a.Name, a.Value)
			}
			if dn, ok := it["default-name"]; ok {
				it["name"] = dn
			} else if it["default"] == "true" && w.byPath[c.Path].resource.Kind == "list" {
				it["name"] = "default" // RouterOS names default items so
			}
		}
		for _, a := range c.Args {
			it[a.Name] = value(c.Path, a.Name, a.Value)
		}
		lists[c.Path] = append(lists[c.Path], it)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		menu := strings.TrimPrefix(r.URL.Path, "/rest")
		if it, ok := singletons[menu]; ok {
			_ = json.NewEncoder(rw).Encode(it)
			return
		}
		items := lists[menu]
		if items == nil {
			items = []client.Item{}
		}
		_ = json.NewEncoder(rw).Encode(items)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Config{URL: srv.URL, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestImportHomeRouter imports home-router's whole export, hardware menus included (LTE, wifi radios,
// the switch chip), from a router that prints its items, and compares the module and import
// blocks with the committed module/tests/home-router.imported.nix and home-router.imports.tf.json, which
// module/tests evaluates through the bridge.
func TestImportHomeRouter(t *testing.T) {
	export, err := os.ReadFile("../../module/tests/home-router.export.rsc")
	if err != nil {
		t.Fatal(err)
	}
	w, _ := newWorld()
	cmds, _ := parseExport(string(export), func(p string) bool { _, ok := w.byPath[p]; return ok })
	res, err := Run(context.Background(), exportRouter(t, cmds), string(export))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range res.Problems {
		t.Errorf("problem: %s", p)
	}
	imported := map[string]int{}
	for _, m := range res.Menus {
		if m.Skipped != "" {
			t.Errorf("skipped %s: %s", m.Path, m.Skipped)
		}
		imported[m.Path] = m.Entries
	}
	for _, p := range []string{"/interface/lte", "/interface/lte/apn", "/interface/wifi", "/interface/ethernet/switch", "/ip/firewall/filter", "/ip/address"} {
		if imported[p] == 0 {
			t.Errorf("%s not imported", p)
		}
	}
	ids := map[string]string{}
	for _, i := range res.Imports {
		ids[i.To] = i.ID
	}
	for to, id := range map[string]string{
		"rosform_interface_wifi.OMITTED_7F3C13":        `{"find":{"default-name":"wifi1"}}`,
		"rosform_interface_lte.lte1":                "lte1", // fixed, still called lte1: by name
		"rosform_ip_ipsec_profile.default":          `{"find":{"default":"true"}}`,
		"rosform_routing_bgp_template.default":      `{"find":{"name":"default"}}`,
		"rosform_interface_ethernet_switch.switch1": "switch1",
		"rosform_ip_firewall_filter.this":           "/ip/firewall/filter",
		"rosform_system_identity.this":              ".",
		"rosform_interface_vlan.vlan20":             "vlan20",
		"rosform_ip_address.OMITTED_7F3C13":       `{"address":"192.0.2.22/30","comment":"OMITTED_7F3C13","interface":"OMITTED_7F3C13","network":"192.0.2.21"}`,
	} {
		if ids[to] != id {
			t.Errorf("import %s: id %q, want %q", to, ids[to], id)
		}
	}
	imports, _ := res.ImportsJSON()
	const nixFile, importsFile = "../../module/tests/home-router.imported.nix", "../../module/tests/home-router.imports.tf.json"
	if *update {
		if err := os.WriteFile(nixFile, []byte(res.Nix), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(importsFile, imports, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for file, want := range map[string]string{nixFile: res.Nix, importsFile: string(imports)} {
		got, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s differs from the import; rerun with -update and review", file)
		}
	}
}

// TestImportFixedByKey: a fixed menu keyed by something other than name (/queue/interface by
// interface) imports as an entry keyed by that value, imported with it.
func TestImportFixedByKey(t *testing.T) {
	export := "/queue interface\nset ether1 queue=ethernet-default\n"
	w, _ := newWorld()
	cmds, _ := parseExport(export, func(p string) bool { _, ok := w.byPath[p]; return ok })
	res, err := Run(context.Background(), exportRouter(t, cmds), export)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) > 0 {
		t.Errorf("problems: %v", res.Problems)
	}
	if !strings.Contains(res.Nix, "  queue.interface.ether1 = {\n    queue = \"ethernet-default\";\n  };\n") {
		t.Errorf("module:\n%s", res.Nix)
	}
	if len(res.Imports) != 1 || res.Imports[0] != (Import{To: "rosform_queue_interface.ether1", ID: "ether1"}) {
		t.Errorf("imports: %v", res.Imports)
	}
}

// itemsRouter serves the given items per menu over REST.
func itemsRouter(t *testing.T, lists map[string][]client.Item) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		items := lists[strings.TrimPrefix(r.URL.Path, "/rest")]
		if items == nil {
			items = []client.Item{}
		}
		_ = json.NewEncoder(rw).Encode(items)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Config{URL: srv.URL, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestImportTableBuiltIn: RouterOS exports a changed built-in item of an ordered menu as "set
// <number>" (the template of /ip/ipsec/policy, here after another policy); it imports as a rule
// with find, in router order, and the import id names the item's find by its .id.
func TestImportTableBuiltIn(t *testing.T) {
	export := "/ip ipsec policy add action=none comment=p2 dst-address=10.3.0.0/16 src-address=10.2.0.0/16\n" +
		"/ip ipsec policy set 1 comment=tmpl dst-address=192.0.2.10/8 src-address=192.0.2.10/8\n"
	c := itemsRouter(t, map[string][]client.Item{"/ip/ipsec/policy": {
		{".id": "*1000001", "action": "none", "comment": "p2", "dst-address": "10.3.0.0/16", "src-address": "10.2.0.0/16", "dynamic": "false"},
		{".id": "*FFFFFF", "default": "true", "template": "true", "comment": "tmpl", "dst-address": "192.0.2.10/8", "src-address": "192.0.2.10/8", "dynamic": "false"},
	}})
	res, err := Run(context.Background(), c, export)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) > 0 {
		t.Errorf("problems: %v", res.Problems)
	}
	want := `  ip.ipsec.policy = [
    {
      action = "none";
      comment = "p2";
      dst-address = "10.3.0.0/16";
      src-address = "10.2.0.0/16";
    }
    {
      find.default = true;
      comment = "tmpl";
      dst-address = "192.0.2.10/8";
      src-address = "192.0.2.10/8";
    }
  ];
`
	if !strings.Contains(res.Nix, want) {
		t.Errorf("module:\n%s", res.Nix)
	}
	if len(res.Imports) != 1 || res.Imports[0].ID != `{"path":"/ip/ipsec/policy","rules":{"*FFFFFF":{"find":{"default":"true"}}}}` {
		t.Errorf("imports: %v", res.Imports)
	}
}

// TestImportUnset: properties an export writes as unset (!name) import as rosform.unset, and the
// import ids name them so the first plan after the import is empty.
func TestImportUnset(t *testing.T) {
	export := "/interface wireguard peers add allowed-address=10.6.0.2/32 !client-listen-port interface=wg1 name=peer1 public-key=\"k1\"\n" +
		"/ip dhcp-client add !dhcp-options disabled=yes interface=ether1 name=c9\n" +
		"/ip address add address=10.9.0.1/24 interface=ether1 !network\n"
	c := itemsRouter(t, map[string][]client.Item{
		"/interface/wireguard/peers": {{".id": "*1", "allowed-address": "10.6.0.2/32", "interface": "wg1", "name": "peer1", "public-key": "k1", "dynamic": "false"}},
		"/ip/dhcp-client":            {{".id": "*2", "disabled": "true", "interface": "ether1", "name": "c9", "dynamic": "false"}},
		"/ip/address":                {{".id": "*3", "address": "10.9.0.1/24", "interface": "ether1", "dynamic": "false"}},
	})
	res, err := Run(context.Background(), c, export)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) > 0 {
		t.Errorf("problems: %v", res.Problems)
	}
	for _, want := range []string{
		"      client-listen-port = rosform.unset;\n",
		"  ip.dhcp-client.c9 = {\n    disabled = true;\n    interface = \"ether1\";\n    dhcp-options = rosform.unset;\n  };\n",
		"    network = rosform.unset;\n",
	} {
		if !strings.Contains(res.Nix, want) {
			t.Errorf("module lacks %q:\n%s", want, res.Nix)
		}
	}
	ids := map[string]string{}
	for _, i := range res.Imports {
		ids[i.To] = i.ID
	}
	for to, id := range map[string]string{
		"rosform_interface_wireguard_peers.this": `{"path":"/interface/wireguard/peers","rules":{"*1":{"unset":["client-listen-port"]}}}`,
		"rosform_ip_dhcp_client.c9":              `{"name":"c9","unset":["dhcp-options"]}`,
		"rosform_ip_address._10-9-0-1-24-ether1": `{"address":"10.9.0.1/24","interface":"ether1","unset":["network"]}`,
	} {
		if ids[to] != id {
			t.Errorf("import %s: %q, want %q (all: %v)", to, ids[to], id, ids)
		}
	}
}
