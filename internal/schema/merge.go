package schema

import (
	"fmt"
	"sort"
	"strings"
)

func (s *Schema) SetSource(source string) {
	for i := range s.Menus {
		s.Menus[i].Source = source
	}
}

func Merge(base, extra *Schema) *Schema {
	out := &Schema{Format: base.Format, RouterOS: base.RouterOS, Menus: make([]Menu, 0, len(base.Menus))}
	have := map[string]bool{}
	for _, m := range base.Menus {
		have[m.Path] = true
		if em, ok := extra.Menu(m.Path); ok {
			m = mergeMenu(m, *em)
		}
		out.Menus = append(out.Menus, m)
	}
	for _, m := range extra.Menus {
		if have[m.Path] {
			continue
		}
		out.Menus = append(out.Menus, m)
		have[m.Path] = true
	}
	sort.Slice(out.Menus, func(i, j int) bool { return out.Menus[i].Path < out.Menus[j].Path })
	for i := range out.Menus {
		parent := &out.Menus[i]
		for _, m := range extra.Menus {
			dir, name := splitPath(m.Path)
			if dir == parent.Path && !contains(parent.Menus, name) {
				parent.Menus = append(append([]string{}, parent.Menus...), name)
				sort.Strings(parent.Menus)
			}
		}
	}
	return out
}

var referenceTypes = map[string]bool{"enum": true, "unknown": true, "string": true}

func mergeMenu(m, extra Menu) Menu {
	m.Commands = append([]string{}, m.Commands...)
	for _, c := range extra.Commands {
		if !contains(m.Commands, c) {
			m.Commands = append(m.Commands, c)
			if m.CommandSources == nil {
				m.CommandSources = map[string]string{}
			}
			m.CommandSources[c] = extra.Source
		}
	}
	sort.Strings(m.Commands)
	props := make([]Property, 0, len(m.Properties))
	for _, p := range m.Properties {
		if ep, ok := extra.Property(p.Name); ok && p.Type != ep.Type && referenceTypes[p.Type] && referenceTypes[ep.Type] {
			p.Suggestions = append(append([]string{}, p.Values...), p.Suggestions...)
			p.Type, p.Values = "string", nil
		}
		props = append(props, p)
	}
	for _, ep := range extra.Properties {
		if _, ok := m.Property(ep.Name); !ok {
			ep.Source = extra.Source
			props = append(props, ep)
		}
	}
	sort.Slice(props, func(i, j int) bool { return props[i].Name < props[j].Name })
	m.Properties = props
	return m
}

func splitPath(p string) (dir, name string) {
	i := strings.LastIndexByte(p, '/')
	dir = p[:i]
	if dir == "" {
		dir = "/"
	}
	return dir, p[i+1:]
}

type Difference struct {
	Path string

	What   string
	Name   string
	Detail string
}

func (d Difference) String() string {
	switch d.What {
	case "menu":
		return fmt.Sprintf("%s: menu missing", d.Path)
	case "command", "property":
		return fmt.Sprintf("%s: %s %s missing", d.Path, d.What, d.Name)
	default:
		return fmt.Sprintf("%s: property %s: %s %s", d.Path, d.Name, d.What, d.Detail)
	}
}

func (d Difference) Missing() bool {
	return d.What == "menu" || d.What == "command" || d.What == "property"
}

func Compare(s, ref *Schema) []Difference {
	var out []Difference
	for _, rm := range ref.Menus {
		m, ok := s.Menu(rm.Path)
		if !ok {
			out = append(out, Difference{Path: rm.Path, What: "menu"})
			continue
		}
		for _, c := range rm.Commands {
			if !contains(m.Commands, c) {
				out = append(out, Difference{Path: rm.Path, What: "command", Name: c})
			}
		}
		for _, rp := range rm.Properties {
			p, ok := m.Property(rp.Name)
			if !ok {
				out = append(out, Difference{Path: rm.Path, What: "property", Name: rp.Name})
				continue
			}
			if a, b := strings.Join(p.In, ","), strings.Join(rp.In, ","); a != b {
				out = append(out, Difference{Path: rm.Path, What: "in", Name: rp.Name, Detail: a + ", reference " + b})
			}
			if a, b := typeName(p), typeName(&rp); a != b {
				out = append(out, Difference{Path: rm.Path, What: "type", Name: rp.Name, Detail: a + ", reference " + b})
			}
		}
	}
	return out
}

func typeName(p *Property) string {
	if p.Type == "union" {
		return "union(" + strings.Join(p.Types, ",") + ")"
	}
	return p.Type
}
