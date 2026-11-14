package provider

import (
	"encoding/json"
)

type Menu struct {
	Path    string `json:"-"`
	Type    string `json:"type"`
	Kind    string `json:"kind"`
	Key     string `json:"key,omitempty"`
	Ordered bool   `json:"ordered,omitempty"`
	Props   []Prop `json:"-"`
}

type Prop struct {
	Name       string
	Attr       string
	Bool       bool
	Settable   bool
	CreateOnly bool
	Sensitive  bool
}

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

type resourceMapMenu struct {
	Menu

	Attributes map[string]string `json:"attributes"`

	Bools []string `json:"bools"`
}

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
