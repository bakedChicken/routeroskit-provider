package schema

import (
	"encoding/json"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strings"
)

// FormatVersion is the version of the schema file format; it changes when a field changes meaning.
const FormatVersion = 1

// Schema is the normalised command tree of one RouterOS version.
type Schema struct {
	Format   int    `json:"format"`
	RouterOS string `json:"routeros"`
	Menus    []Menu `json:"menus"`
}

// A Menu is a dir or path node of the command tree, such as /ip/address.
type Menu struct {
	Path     string `json:"path"`     // /ip/address
	NodeType string `json:"nodeType"` // dir or path
	// Source names the router the menu was recorded on, such as "chr" or "home-router": a schema
	// merged from several recordings (see Merge) says where each menu came from.
	Source string `json:"source,omitempty"`
	// Kind is "list" (add and remove), "singleton" (set without numbers), "fixed" (set with
	// numbers but no add: a fixed set of items such as /interface/ethernet) or "none".
	Kind     string   `json:"kind"`
	Ordered  bool     `json:"ordered,omitempty"` // has move: rule order matters
	Commands []string `json:"commands,omitempty"`
	Menus    []string `json:"menus,omitempty"` // child menus, by name
	// CommandSources names the router of each command that Merge added from another router.
	CommandSources map[string]string `json:"commandSources,omitempty"`
	Properties     []Property        `json:"properties,omitempty"`
}

// A Property is a value of the items of a menu: an argument of add or set, or a value that get
// returns.
type Property struct {
	Name string `json:"name"`
	// Source names the router the property was recorded on when Merge added it from another
	// router than its menu's.
	Source string `json:"source,omitempty"`
	// In lists where the property appears: "add", "get" (readable) and "set".
	In []string `json:"in"`
	// ReadOnly: readable, not settable. CreateOnly: given to add, not to set, in a menu that
	// has set. WriteOnly: settable, not readable (secrets, actions).
	ReadOnly   bool `json:"readOnly,omitempty"`
	CreateOnly bool `json:"createOnly,omitempty"`
	WriteOnly  bool `json:"writeOnly,omitempty"`
	// Type is bool, enum, int, string, duration, ipv4, ipv4-prefix, ipv4-range, ipv6,
	// ipv6-prefix, mac, union (see Types) or unknown (inspect gives no syntax).
	Type  string   `json:"type"`
	Types []string `json:"types,omitempty"`
	Min   *Number  `json:"min,omitempty"`
	Max   *Number  `json:"max,omitempty"`
	// Values are the members of a closed enum. Suggestions are values the console completes
	// for an open type; on a configured router they include object names (interfaces,
	// address lists). Keywords are special values such as auto or unlimited.
	Values      []string `json:"values,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Negatable   bool     `json:"negatable,omitempty"` // accepts a leading !
	Multiple    bool     `json:"multiple,omitempty"`  // a comma-separated list
	// Syntax is the inspect syntax, one entry per row that defines a form:
	// "<indent><Symbol>: <text>".
	Syntax []string `json:"syntax,omitempty"`
}

// Number is a decimal integer kept as written, so 64-bit bounds survive JSON.
type Number string

// MarshalJSON writes the number as a JSON number.
func (n Number) MarshalJSON() ([]byte, error) { return []byte(n), nil }

// UnmarshalJSON reads a JSON number.
func (n *Number) UnmarshalJSON(b []byte) error { *n = Number(b); return nil }

// number normalises a decimal integer ("00" becomes "0").
func number(s string) Number {
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return Number(s)
	}
	return Number(n.String())
}

// metaArgs are arguments of add and set that address items rather than set properties.
var metaArgs = map[string]bool{"numbers": true, "copy-from": true, "place-before": true}

// Build normalises a recording into a schema. The result is deterministic: menus and properties
// are sorted by name.
func Build(version string, rec *Recording) *Schema {
	s := &Schema{Format: FormatVersion, RouterOS: version, Menus: []Menu{}}
	for _, p := range sortedKeys(rec.Menus) {
		if p == "" {
			continue // the root: scripting commands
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
		// The syntax of set wins: it is what changes an existing item.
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

// typeProperty derives the type of a property from its syntax rows and value completions.
func typeProperty(p *Property, rows []SyntaxRow, comps []Completion) {
	kinds := map[string]bool{}
	hasText := false
	for i, r := range rows {
		text := strings.TrimSpace(r.Text)
		// An explanation that names a value (an enum member, an object) describes it; it is
		// not a form.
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

// WriteTo writes the schema as indented JSON with a trailing newline.
func (s *Schema) WriteTo(w io.Writer) (int64, error) {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return 0, err
	}
	n, err := w.Write(append(b, '\n'))
	return int64(n), err
}

// Menu returns the menu with the given slash path, such as /ip/address.
func (s *Schema) Menu(path string) (*Menu, bool) {
	i := sort.Search(len(s.Menus), func(i int) bool { return s.Menus[i].Path >= path })
	if i < len(s.Menus) && s.Menus[i].Path == path {
		return &s.Menus[i], true
	}
	return nil, false
}

// Property returns the property with the given name.
func (m *Menu) Property(name string) (*Property, bool) {
	for i := range m.Properties {
		if m.Properties[i].Name == name {
			return &m.Properties[i], true
		}
	}
	return nil, false
}
