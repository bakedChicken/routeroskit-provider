package schema

import (
	"strings"
	"testing"
)

func TestBuildMenus(t *testing.T) {
	s := recorded(t)
	for path, want := range map[string]struct {
		kind    string
		ordered bool
	}{
		"/ip/address":         {"list", false},
		"/ip/firewall/filter": {"list", true},
		"/system/identity":    {"singleton", false},
		"/interface/ethernet": {"fixed", false},
		"/ip/service":         {"fixed", false},
		"/ip":                 {"none", false},
	} {
		m, ok := s.Menu(path)
		if !ok {
			t.Errorf("%s missing", path)
			continue
		}
		if m.Kind != want.kind || m.Ordered != want.ordered {
			t.Errorf("%s: kind %s ordered %t, want %s %t", path, m.Kind, m.Ordered, want.kind, want.ordered)
		}
	}
	for i := 1; i < len(s.Menus); i++ {
		if s.Menus[i-1].Path >= s.Menus[i].Path {
			t.Fatalf("menus not sorted: %s before %s", s.Menus[i-1].Path, s.Menus[i].Path)
		}
	}
}

func TestBuildProperties(t *testing.T) {
	s := recorded(t)
	prop := func(menu, name string) *Property {
		t.Helper()
		m, ok := s.Menu(menu)
		if !ok {
			t.Fatalf("%s missing", menu)
		}
		p, ok := m.Property(name)
		if !ok {
			t.Fatalf("%s %s missing", menu, name)
		}
		return p
	}
	if p := prop("/ip/firewall/filter", "action"); p.Type != "enum" || !contains(p.Values, "accept") || !contains(p.Values, "fasttrack-connection") {
		t.Errorf("action: %+v", p)
	}
	if p := prop("/ip/firewall/filter", "disabled"); p.Type != "bool" {
		t.Errorf("disabled: %+v", p)
	}
	if p := prop("/ip/firewall/filter", "dst-port"); p.Type != "int" || p.Max == nil || *p.Max != "65535" || !p.Negatable || !p.Multiple {
		t.Errorf("dst-port: %+v", p)
	}
	if p := prop("/ip/firewall/filter", "chain"); p.Type != "string" || !contains(p.Suggestions, "input") {
		t.Errorf("chain: %+v", p)
	}
	if p := prop("/ip/firewall/filter", "bytes"); !p.ReadOnly || strings.Join(p.In, ",") != "get" {
		t.Errorf("bytes: %+v", p)
	}
	if p := prop("/ip/address", "address"); p.ReadOnly || strings.Join(p.In, ",") != "add,get,set" {
		t.Errorf("address: %+v", p)
	}
	if p := prop("/ip/address", "actual-interface"); !p.ReadOnly {
		t.Errorf("actual-interface: %+v", p)
	}
	if p := prop("/system/identity", "name"); p.Type != "string" || strings.Join(p.In, ",") != "get,set" {
		t.Errorf("identity name: %+v", p)
	}
	if p := prop("/interface/bridge", "mtu"); !contains(p.Keywords, "auto") {
		t.Errorf("bridge mtu: %+v", p)
	}
	if p := prop("/ip/dns", "cache-used"); !p.ReadOnly {
		t.Errorf("cache-used: %+v", p)
	}
	m, _ := s.Menu("/ip/address")
	for _, p := range m.Properties {
		if metaArgs[p.Name] {
			t.Errorf("meta argument %s listed as a property", p.Name)
		}
	}
}

func TestTypeProperty(t *testing.T) {
	for name, tc := range map[string]struct {
		rows  []SyntaxRow
		comps []Completion
		want  string
	}{
		"empty syntax, yes/no":     {[]SyntaxRow{{SymbolType: "definition"}}, []Completion{{"arg", "no"}, {"arg", "yes"}}, "bool"},
		"empty syntax, members":    {[]SyntaxRow{{SymbolType: "definition"}}, []Completion{{"none", "stp"}, {"none", "rstp"}}, "enum"},
		"time":                     {[]SyntaxRow{{SymbolType: "definition", Symbol: "T", Text: "time interval"}}, nil, "duration"},
		"mac":                      {[]SyntaxRow{{SymbolType: "definition", Text: "AB:CD    (MAC address)"}}, nil, "mac"},
		"union":                    {[]SyntaxRow{{SymbolType: "definition", Text: "A.B.C.D    (IP address)"}, {Nested: 1, SymbolType: "definition", Text: "0..32    (integer number)"}}, nil, "union"},
		"object names":             {[]SyntaxRow{{SymbolType: "definition", Symbol: "Interface"}, {Nested: 1, SymbolType: "definition", Text: "ether1 | ..."}}, []Completion{{"none", "ether1"}}, "string"},
		"nothing at all":           {nil, nil, "unknown"},
		"keyword only (mtu, auto)": {[]SyntaxRow{{SymbolType: "definition"}}, []Completion{{"arg", "auto"}}, "unknown"},
	} {
		var p Property
		typeProperty(&p, tc.rows, tc.comps)
		if p.Type != tc.want {
			t.Errorf("%s: type %s, want %s (%+v)", name, p.Type, tc.want, p)
		}
	}
}
