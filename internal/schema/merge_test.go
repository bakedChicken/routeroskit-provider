package schema

import (
	"strings"
	"testing"
)

func testSchema(source string, menus ...Menu) *Schema {
	s := &Schema{Format: FormatVersion, RouterOS: "7.25", Menus: menus}
	s.SetSource(source)
	return s
}

func TestMergeAddsMenusOnlyExtraHas(t *testing.T) {
	base := testSchema("chr",
		Menu{Path: "/interface", NodeType: "path", Kind: "none", Menus: []string{"bridge"}},
		Menu{Path: "/interface/bridge", NodeType: "dir", Kind: "list", Properties: []Property{{Name: "mtu", Type: "unknown"}}},
	)
	extra := testSchema("home-router",
		Menu{Path: "/interface", NodeType: "path", Kind: "none", Menus: []string{"bridge", "wifi"}},
		Menu{Path: "/interface/bridge", NodeType: "dir", Kind: "list", Properties: []Property{{Name: "mtu", Type: "int"}}},
		Menu{Path: "/interface/wifi", NodeType: "dir", Kind: "list", Menus: []string{"channel"}},
		Menu{Path: "/interface/wifi/channel", NodeType: "dir", Kind: "list"},
	)
	got := Merge(base, extra)
	var paths []string
	for _, m := range got.Menus {
		paths = append(paths, m.Path+"="+m.Source)
	}
	if want := "/interface=chr /interface/bridge=chr /interface/wifi=home-router /interface/wifi/channel=home-router"; strings.Join(paths, " ") != want {
		t.Fatalf("menus %q, want %q", strings.Join(paths, " "), want)
	}
	if m, _ := got.Menu("/interface"); strings.Join(m.Menus, ",") != "bridge,wifi" {
		t.Errorf("/interface children %v", m.Menus)
	}
	if m, _ := got.Menu("/interface/bridge"); m.Properties[0].Type != "unknown" {
		t.Errorf("a menu both have is not taken from base: %+v", m)
	}
	if b, _ := base.Menu("/interface"); len(b.Menus) != 1 {
		t.Errorf("merge changed base: %v", b.Menus)
	}
}

func TestCompare(t *testing.T) {
	s := testSchema("chr",
		Menu{Path: "/ip/address", Commands: []string{"add", "set"}, Properties: []Property{
			{Name: "address", In: []string{"add", "get", "set"}, Type: "ipv4-prefix"},
			{Name: "interface", In: []string{"add", "get", "set"}, Type: "unknown"},
		}},
	)
	ref := testSchema("home-router",
		Menu{Path: "/ip/address", Commands: []string{"add", "remove", "set"}, Properties: []Property{
			{Name: "address", In: []string{"add", "get", "set"}, Type: "ipv4-prefix", Suggestions: []string{"x"}},
			{Name: "interface", In: []string{"add", "set"}, Type: "enum", Values: []string{"ether1"}},
			{Name: "network", In: []string{"add", "get", "set"}, Type: "ipv4"},
		}},
		Menu{Path: "/interface/lte"},
	)
	var got []string
	missing := 0
	for _, d := range Compare(s, ref) {
		got = append(got, d.String())
		if d.Missing() {
			missing++
		}
	}
	want := []string{
		"/ip/address: command remove missing",
		"/ip/address: property interface: in add,get,set, reference add,set",
		"/ip/address: property interface: type unknown, reference enum",
		"/ip/address: property network missing",
		"/interface/lte: menu missing",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if missing != 3 {
		t.Errorf("%d missing, want 3", missing)
	}
}
