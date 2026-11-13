package provider

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func propOf(t *testing.T, typ, attr string) prop {
	t.Helper()
	for _, p := range specByType(t, typ).Props {
		if p.Attr == attr {
			return p
		}
	}
	t.Fatalf("%s has no %s", typ, attr)
	return prop{}
}

func validate(p prop, v string) string {
	var resp validator.StringResponse
	for _, c := range p.validators() {
		c.ValidateString(context.Background(), validator.StringRequest{Path: path.Root(p.Attr), ConfigValue: types.StringValue(v)}, &resp)
	}
	if resp.Diagnostics.HasError() {
		return resp.Diagnostics.Errors()[0].Detail()
	}
	return ""
}

func TestValueChecks(t *testing.T) {
	for _, c := range []struct {
		typ, attr, value string
		ok               bool
	}{
		{"interface_vlan", "vlan_id", "20", true},
		{"interface_vlan", "vlan_id", "4095", false},
		{"interface_vlan", "vlan_id", "twenty", false},
		{"ip_firewall_filter", "dst_port", "22,80,8000-8080", true},
		{"ip_firewall_filter", "dst_port", "!22", true},
		{"ip_firewall_filter", "dst_port", "70000", false},
		{"ip_firewall_filter", "protocol", "tcp", true}, // a completion of the int-typed protocol
		{"ip_firewall_filter", "protocol", "6", true},
		{"ip_firewall_filter", "protocol", "tpc", false},
		{"ip_firewall_filter", "ipsec_policy", "in,ipsec", true}, // a member followed by ","
		{"ip_firewall_filter", "ipsec_policy", "sideways,ipsec", false},
		{"ip_firewall_mangle", "new_ttl", "set:64", true}, // a member followed by ":"
		{"interface_bridge", "protocol_mode", "rstp", true},
		{"interface_bridge", "protocol_mode", "rtsp", false},
		{"interface_bridge", "frame_types", "", true}, // the empty value is RouterOS's to judge
	} {
		got := validate(propOf(t, c.typ, c.attr), c.value)
		if (got == "") != c.ok {
			t.Errorf("%s %s=%q: error %q, want ok %v", c.typ, c.attr, c.value, got, c.ok)
		}
	}
	if got := validate(propOf(t, "interface_vlan", "vlan_id"), "4095"); !strings.Contains(got, "1..4094") {
		t.Errorf("message %q does not give the range", got)
	}
	// Not checked: strings, references (one-value enums such as profile "default"), addresses.
	for typ, attr := range map[string]string{"interface_macsec": "profile", "ip_dhcp_server": "parent_queue", "ip_address": "address", "interface_vlan": "interface", "interface_l2tp_client": "keepalive_timeout"} {
		if p := propOf(t, typ, attr); p.check != nil {
			t.Errorf("%s %s is checked as %s", typ, attr, p.check.typ)
		}
	}
}

// TestHomeRouterValuesPass: every value of home-router's model (module/tests/home-router.json, as the bridge
// passes them to the provider) passes the provider's checks.
func TestHomeRouterValuesPass(t *testing.T) {
	b, err := os.ReadFile("../../module/tests/home-router.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Menus []struct {
			Path       string
			Properties map[string]string
			Entries    []struct{ Properties map[string]string }
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	specs, err := embeddedSpecs()
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]*menuSpec{}
	for i := range specs {
		byPath[specs[i].Path] = &specs[i]
	}
	checked := 0
	for _, m := range doc.Menus {
		spec := byPath[m.Path]
		if spec == nil {
			t.Errorf("no resource for %s", m.Path)
			continue
		}
		all := []map[string]string{m.Properties}
		for _, e := range m.Entries {
			all = append(all, e.Properties)
		}
		for _, props := range all {
			for _, p := range spec.Props {
				v, ok := props[p.Name]
				if !ok || p.check == nil {
					continue
				}
				checked++
				if msg := validate(p, v); msg != "" {
					t.Errorf("%s: %s", m.Path, msg)
				}
			}
		}
	}
	if checked < 50 {
		t.Errorf("only %d values checked", checked)
	}
}
