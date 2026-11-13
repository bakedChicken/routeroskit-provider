package provider

import (
	"encoding/json"
)

// Menu describes the resource of one RouterOS menu for programs other than the provider: the
// importer and the Nix bridge (through ResourceMap).
type Menu struct {
	Path    string `json:"-"`
	Type    string `json:"type"`          // resource type, such as rosform_ip_address
	Kind    string `json:"kind"`          // singleton, list, fixed, unkeyed or table
	Key     string `json:"key,omitempty"` // list and fixed: the key property (name)
	Ordered bool   `json:"ordered,omitempty"`
	Props   []Prop `json:"-"`
}

// Prop is one property of a Menu.
type Prop struct {
	Name       string
	Attr       string
	Bool       bool
	Settable   bool
	CreateOnly bool
	Sensitive  bool
}

// Menus returns the resources the provider generates from the embedded schema, sorted by type.
func Menus() ([]Menu, error) {
	specs, err := embeddedSpecs()
	if err != nil {
		return nil, err
	}
	out := make([]Menu, len(specs))
	for i, s := range specs {
		m := Menu{Path: s.Path, Type: "rosform_" + s.TypeName, Kind: s.Kind.String(), Ordered: s.Kind == kindTable}
		if s.Key != nil {
			m.Key = s.Key.Name
		}
		for _, p := range s.Props {
			m.Props = append(m.Props, Prop{Name: p.Name, Attr: p.Attr, Bool: p.Bool, Settable: p.Settable, CreateOnly: p.CreateOnly, Sensitive: p.Sensitive})
		}
		out[i] = m
	}
	return out, nil
}

// resourceMapMenu is one menu of the resource map.
type resourceMapMenu struct {
	Menu
	// Attributes maps each settable property, and the key, to its attribute name.
	Attributes map[string]string `json:"attributes"`
	// Bools are the settable properties whose attributes are booleans.
	Bools []string `json:"bools"`
}

// ResourceMap is schema/routeros-7.25.resources.json: for every menu with a resource, its type,
// kind, key and the attribute names of its settable properties. The Nix bridge reads it to write
// OpenTofu configuration with the provider's names.
func ResourceMap() ([]byte, error) {
	menus, err := Menus()
	if err != nil {
		return nil, err
	}
	out := map[string]resourceMapMenu{}
	for _, m := range menus {
		r := resourceMapMenu{Menu: m, Attributes: map[string]string{}, Bools: []string{}}
		for _, p := range m.Props {
			if !p.Settable && p.Name != m.Key {
				continue
			}
			r.Attributes[p.Name] = p.Attr
			if p.Bool {
				r.Bools = append(r.Bools, p.Name)
			}
		}
		out[m.Path] = r
	}
	b, err := json.MarshalIndent(map[string]any{"format": 1, "routeros": "7.25", "menus": out}, "", " ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
