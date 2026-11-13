package schema

import (
	"fmt"
	"sort"
	"strings"
)

// SetSource marks every menu of the schema as recorded on the named router.
func (s *Schema) SetSource(source string) {
	for i := range s.Menus {
		s.Menus[i].Source = source
	}
}

// Merge returns base completed from extra, a schema of another router of the same version (such
// as home-router's next to a clean CHR's):
//   - menus only extra has (packages or hardware base lacks: containers, the switch chip) are
//     added with their Source and listed among the child menus of their parent;
//   - in menus both have, commands and properties only extra has are added, marked with extra's
//     source (CommandSources, Property.Source);
//   - a property both have whose type differs between the two, one of them an enum, unknown or
//     string, refers to objects of the router's configuration: on a clean router a reference
//     with one candidate looks like an enum, with none it has no syntax at all. It becomes a
//     string with base's values as suggestions.
//
// Everything else is taken from base unchanged.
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

// A Difference is something the reference schema has that the other lacks or has otherwise.
type Difference struct {
	Path string // menu path
	// What is "menu" (the menu is missing), "command" or "property" (missing from the menu),
	// "in" (the property appears in other commands) or "type" (it has another type).
	What   string
	Name   string // command or property name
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

// Missing reports whether the difference is something the reference has and the schema lacks
// (a menu, command or property), as opposed to a property that differs.
func (d Difference) Missing() bool {
	return d.What == "menu" || d.What == "command" || d.What == "property"
}

// Compare lists what ref has that s lacks or has otherwise: menus, commands and properties
// (by name), where properties appear and their types. Values that name objects (suggestions,
// enum members, syntax text) are not compared: they depend on the router's configuration.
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
