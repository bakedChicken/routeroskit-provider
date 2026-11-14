package schema

import (
	"encoding/json"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strings"
)

const FormatVersion = 1

type Schema struct {
	Format   int    `json:"format"`
	RouterOS string `json:"routeros"`
	Menus    []Menu `json:"menus"`
}

type Menu struct {
	Path     string `json:"path"`
	NodeType string `json:"nodeType"`

	Source string `json:"source,omitempty"`

	Kind     string   `json:"kind"`
	Ordered  bool     `json:"ordered,omitempty"`
	Commands []string `json:"commands,omitempty"`
	Menus    []string `json:"menus,omitempty"`

	CommandSources map[string]string `json:"commandSources,omitempty"`
	Properties     []Property        `json:"properties,omitempty"`
}

type Property struct {
	Name string `json:"name"`

	Source string `json:"source,omitempty"`

	In []string `json:"in"`

	ReadOnly   bool `json:"readOnly,omitempty"`
	CreateOnly bool `json:"createOnly,omitempty"`
	WriteOnly  bool `json:"writeOnly,omitempty"`

	Type  string   `json:"type"`
	Types []string `json:"types,omitempty"`
	Min   *Number  `json:"min,omitempty"`
	Max   *Number  `json:"max,omitempty"`

	Values      []string `json:"values,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Negatable   bool     `json:"negatable,omitempty"`
	Multiple    bool     `json:"multiple,omitempty"`

	Syntax []string `json:"syntax,omitempty"`
}

type Number string

func (n Number) MarshalJSON() ([]byte, error) { return []byte(n), nil }

func (n *Number) UnmarshalJSON(b []byte) error { *n = Number(b); return nil }

func number(s string) Number {
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return Number(s)
	}
	return Number(n.String())
}

var metaArgs = map[string]bool{"numbers": true, "copy-from": true, "place-before": true}

func Build(version string, rec *Recording) *Schema {
	s := &Schema{Format: FormatVersion, RouterOS: version, Menus: []Menu{}}
	for _, p := range sortedKeys(rec.Menus) {
		if p == "" {
			continue
		}
		s.Menus = append(s.Menus, buildMenu(p, rec.Menus[p], rec))
	}
	sort.Slice(s.Menus, func(i, j int) bool { return s.Menus[i].Path < s.Menus[j].Path })
	return s
}

func buildMenu(p string, raw *RawMenu, rec *Recording) Menu {
	m := Menu{Path: "/" + strings.ReplaceAll(p, ",", "/"), NodeType: raw.NodeType}
	cmds := map[string]bool{}
	for _, c := range raw.Children {
		switch c.NodeType {
		case "cmd":
			cmds[c.Name] = true
			m.Commands = append(m.Commands, c.Name)
		case "dir", "path":
			m.Menus = append(m.Menus, c.Name)
		}
	}
	sort.Strings(m.Commands)
	sort.Strings(m.Menus)
	addArgs, setArgs := rec.Args[p+",add"], rec.Args[p+",set"]
	switch {
	case cmds["add"] && cmds["remove"]:
		m.Kind = "list"
	case cmds["set"] && !contains(setArgs, "numbers"):
		m.Kind = "singleton"
	case cmds["set"]:
		m.Kind = "fixed"
	default:
		m.Kind = "none"
	}
	m.Ordered = cmds["move"]

	in := map[string]map[string]bool{}
	mark := func(name, list string) {
		if metaArgs[name] {
			return
		}
		if in[name] == nil {
			in[name] = map[string]bool{}
		}
		in[name][list] = true
	}
	for _, a := range addArgs {
		mark(a, "add")
	}
	for _, a := range setArgs {
		mark(a, "set")
	}
	for _, v := range rec.Values[p] {
		if v.Style == "none" {
			mark(v.Value, "get")
		}
	}
	for _, name := range sortedKeys(in) {
		lists := in[name]
		prop := Property{Name: name}
		for _, l := range []string{"add", "get", "set"} {
			if lists[l] {
				prop.In = append(prop.In, l)
			}
		}
		prop.ReadOnly = lists["get"] && !lists["add"] && !lists["set"]
		prop.CreateOnly = lists["add"] && !lists["set"] && cmds["set"]
		prop.WriteOnly = !lists["get"] && cmds["get"] && (lists["add"] || lists["set"])

		argPath := p + ",set," + name
		if !lists["set"] {
			argPath = p + ",add," + name
		}
		if lists["set"] || lists["add"] {
			rows, _ := rec.SyntaxOf(argPath)
			typeProperty(&prop, rows, rec.CompletionsOf(argPath))
		} else {
			prop.Type = "unknown"
		}
		m.Properties = append(m.Properties, prop)
	}
	return m
}

var (
	rangeRE  = regexp.MustCompile(`^(-?\d+)\.\.(-?\d+)(\s|$)`)
	kindsRES = []struct {
		re   *regexp.Regexp
		kind string
	}{
		{regexp.MustCompile(`\(integer number\)|^integer value|^-?\d+\.\.-?\d+$`), "int"},
		{regexp.MustCompile(`time interval`), "duration"},
		{regexp.MustCompile(`\(IP address range\)`), "ipv4-range"},
		{regexp.MustCompile(`\(IP prefix\)`), "ipv4-prefix"},
		{regexp.MustCompile(`\(IP address\)|^IPv4 address$`), "ipv4"},
		{regexp.MustCompile(`\(IPv6 prefix\)`), "ipv6-prefix"},
		{regexp.MustCompile(`\(IPv6 address\)|^IPv6 address$`), "ipv6"},
		{regexp.MustCompile(`\(MAC address\)`), "mac"},
		{regexp.MustCompile(`string value`), "string"},
	}
	multipleRE = regexp.MustCompile(`\[,|,[A-Za-z]+\*\]|max \d+ times`)
)

func typeProperty(p *Property, rows []SyntaxRow, comps []Completion) {
	kinds := map[string]bool{}
	hasText := false
	for i, r := range rows {
		text := strings.TrimSpace(r.Text)

		describes := r.SymbolType == "explanation" && r.Symbol != "" && r.Nested > 0
		if text != "" && !describes {
			hasText = true
			p.Syntax = append(p.Syntax, syntaxLine(r))
		} else if text == "" && r.Symbol != "" && r.SymbolType == "definition" {
			p.Syntax = append(p.Syntax, syntaxLine(r))
		}
		if describes || text == "" {
			continue
		}
		for _, k := range kindsRES {
			if k.re.MatchString(text) {
				kinds[k.kind] = true
				break
			}
		}
		if m := rangeRE.FindStringSubmatch(text); m != nil && p.Min == nil && kinds["int"] {
			lo, hi := number(m[1]), number(m[2])
			p.Min, p.Max = &lo, &hi
		}
		if i == 0 || r.Nested <= 1 {
			if strings.HasPrefix(text, "[!]") {
				p.Negatable = true
			}
		}
		if multipleRE.MatchString(text) {
			p.Multiple = true
		}
	}
	var names, keywords []string
	yes, no := false, false
	for _, c := range comps {
		switch {
		case c.Style == "arg" && c.Value == "yes":
			yes = true
		case c.Style == "arg" && c.Value == "no":
			no = true
		case c.Style == "arg":
			keywords = append(keywords, c.Value)
		default:
			names = append(names, c.Value)
		}
	}
	switch {
	case yes && no && len(names) == 0 && len(kinds) == 0:
		p.Type = "bool"
	case !hasText && len(names) > 0:
		p.Type = "enum"
		p.Values = names
	case len(kinds) == 1:
		for k := range kinds {
			p.Type = k
		}
	case len(kinds) > 1:
		p.Type = "union"
		p.Types = sortedKeys(kinds)
	case hasText || len(names) > 0:
		p.Type = "string"
	default:
		p.Type = "unknown"
	}
	if p.Type != "enum" {
		p.Suggestions = names
	}
	if (yes || no) && p.Type != "bool" {
		if yes {
			keywords = append(keywords, "yes")
		}
		if no {
			keywords = append(keywords, "no")
		}
	}
	sort.Strings(keywords)
	p.Keywords = keywords
	if p.Type != "int" && !contains(p.Types, "int") {
		p.Min, p.Max = nil, nil
	}
}

func syntaxLine(r SyntaxRow) string {
	line := strings.Repeat("  ", r.Nested)
	if r.Symbol != "" {
		line += strings.TrimSpace(r.Symbol) + ": "
	}
	return strings.TrimRight(line+strings.Join(strings.Fields(r.Text), " "), " ")
}

func (s *Schema) WriteTo(w io.Writer) (int64, error) {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return 0, err
	}
	n, err := w.Write(append(b, '\n'))
	return int64(n), err
}

func (s *Schema) Menu(path string) (*Menu, bool) {
	i := sort.Search(len(s.Menus), func(i int) bool { return s.Menus[i].Path >= path })
	if i < len(s.Menus) && s.Menus[i].Path == path {
		return &s.Menus[i], true
	}
	return nil, false
}

func (m *Menu) Property(name string) (*Property, bool) {
	for i := range m.Properties {
		if m.Properties[i].Name == name {
			return &m.Properties[i], true
		}
	}
	return nil, false
}
