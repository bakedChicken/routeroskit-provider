package provider

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	rosschema "github.com/bakedChicken/rosform/internal/schema"
)

type kind int

const (
	kindSingleton kind = iota

	kindList

	kindFixed

	kindTable

	kindUnkeyed
)

func (k kind) String() string {
	return [...]string{"singleton", "list", "fixed", "table", "unkeyed"}[k]
}

type prop struct {
	Name       string
	Attr       string
	Bool       bool
	Settable   bool
	CreateOnly bool
	Sensitive  bool
	check      *valueCheck
}

type menuSpec struct {
	Path     string
	TypeName string
	Kind     kind
	Key      *prop
	Props    []prop
}

func (m *menuSpec) settable() []prop {
	var out []prop
	for _, p := range m.Props {
		if p.Settable {
			out = append(out, p)
		}
	}
	return out
}

var reservedAttrs = []string{
	"connection", "count", "depends_on", "for_each", "lifecycle", "provider", "provisioner", "id",
	"find", "builtin", "unset",
}

var nonIdent = regexp.MustCompile(`[^a-z0-9]+`)

func identifier(s string) string {
	s = strings.Trim(nonIdent.ReplaceAllString(strings.ToLower(s), "_"), "_")
	if s == "" {
		return "p"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "p" + s
	}
	return s
}

func typeName(path string) string {
	return identifier(path)
}

var sensitiveName = regexp.MustCompile(`password|passphrase|secret|private-key|psk|preshared|-key$|^key$`)

func buildSpecs(s *rosschema.Schema) ([]menuSpec, error) {
	var specs []menuSpec
	seen := map[string]string{}
	for i := range s.Menus {
		m := &s.Menus[i]
		spec, ok := buildSpec(m)
		if !ok {
			continue
		}
		if other, dup := seen[spec.TypeName]; dup {
			return nil, fmt.Errorf("menus %s and %s both map to resource %s", other, m.Path, spec.TypeName)
		}
		seen[spec.TypeName] = m.Path
		specs = append(specs, spec)
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].TypeName < specs[j].TypeName })
	return specs, nil
}

func buildSpec(m *rosschema.Menu) (menuSpec, bool) {
	spec := menuSpec{Path: m.Path, TypeName: typeName(m.Path)}
	switch {
	case m.Kind == "singleton":
		spec.Kind = kindSingleton
	case m.Kind == "list" && m.Ordered:
		spec.Kind = kindTable
	case m.Kind == "list" && namedList(m):
		spec.Kind = kindList
	case m.Kind == "list":
		spec.Kind = kindUnkeyed
	case m.Kind == "fixed":
		spec.Kind = kindFixed
	default:
		return spec, false
	}
	used := map[string]bool{}
	anySettable := false
	for i := range m.Properties {
		p := &m.Properties[i]
		in := func(c string) bool { return slices.Contains(p.In, c) }
		var settable bool
		switch spec.Kind {
		case kindSingleton, kindFixed:
			settable = in("set")
		default:
			settable = in("add") || in("set")
		}
		if !settable && !in("get") {
			continue
		}
		attr := identifier(p.Name)
		if slices.Contains(reservedAttrs, attr) {
			attr = "ros_" + attr
		}
		for used[attr] {
			attr += "_"
		}
		used[attr] = true
		var check *valueCheck
		if settable && p.Type != "bool" {
			check = newCheck(p)
		}
		spec.Props = append(spec.Props, prop{
			Name:       p.Name,
			Attr:       attr,
			Bool:       p.Type == "bool",
			Settable:   settable,
			CreateOnly: spec.Kind != kindSingleton && spec.Kind != kindFixed && in("add") && !in("set") && slices.Contains(m.Commands, "set"),
			Sensitive:  sensitiveName.MatchString(p.Name),
			check:      check,
		})
		anySettable = anySettable || settable
	}
	if !anySettable {
		return spec, false
	}
	if spec.Kind == kindList || spec.Kind == kindFixed {
		key := chooseKey(spec.Kind, m)
		if key == "" {
			return spec, false
		}
		for i := range spec.Props {
			if spec.Props[i].Name == key {
				spec.Key = &spec.Props[i]
			}
		}
	}
	return spec, true
}

func namedList(m *rosschema.Menu) bool {
	p, ok := m.Property("name")
	return ok && slices.Contains(p.In, "add")
}

func chooseKey(k kind, m *rosschema.Menu) string {
	if p, ok := m.Property("name"); ok {
		switch {
		case k == kindList && slices.Contains(p.In, "add"), k == kindFixed && slices.Contains(p.In, "get"):
			return "name"
		}
		return ""
	}
	if k != kindFixed {
		return ""
	}
	base := path.Base(m.Path)
	if p, ok := m.Property(base); ok && slices.Contains(p.In, "get") && !slices.Contains(p.In, "set") && !slices.Contains(p.In, "add") {
		return base
	}
	return ""
}

func NoResourceReason(m *rosschema.Menu) string {
	if _, ok := buildSpec(m); ok {
		return ""
	}
	switch {
	case m.Kind == "none":
		return "no add or set"
	case m.Kind == "fixed" && chooseKey(kindFixed, m) == "" && hasSettable(m, "set"):
		if p, ok := m.Property(path.Base(m.Path)); ok && slices.Contains(p.In, "set") {
			return "a fixed menu whose items are identified by the settable " + p.Name
		}
		return "a fixed menu without a key: neither name nor a read-only " + path.Base(m.Path) + " identifies its items (run-time state)"
	}
	return "no settable property"
}

func hasSettable(m *rosschema.Menu, cmd string) bool {
	for _, p := range m.Properties {
		if slices.Contains(p.In, cmd) {
			return true
		}
	}
	return false
}

func loadSchema(data []byte) (*rosschema.Schema, error) {
	var s rosschema.Schema
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parsing the RouterOS schema: %w", err)
	}
	if s.Format != 1 {
		return nil, fmt.Errorf("RouterOS schema format %d, want 1", s.Format)
	}
	return &s, nil
}
