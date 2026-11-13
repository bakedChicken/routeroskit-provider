package importer

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var nixIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_'-]*$`)

// nixName is an attribute name, quoted unless it is an identifier.
func nixName(s string) string {
	if nixIdent.MatchString(s) && !nixKeyword[s] {
		return s
	}
	return nixString(s)
}

var nixKeyword = map[string]bool{
	"if": true, "then": true, "else": true, "assert": true, "with": true, "let": true, "in": true,
	"rec": true, "inherit": true, "or": true,
}

func nixString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteString(`\$`)
			} else {
				b.WriteByte(c)
			}
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func nixPath(location []string) string {
	parts := make([]string, len(location))
	for i, l := range location {
		parts[i] = nixName(l)
	}
	return strings.Join(parts, ".")
}

// nixValue writes a value RouterOS printed: a Nix bool for yes/no properties, rosform.raw for
// an empty value of a typed property (the empty list band="" of the int-typed LTE band), else a
// string.
func nixValue(mi *menuInfo, name, v string) string {
	p, ok := mi.schema.Property(name)
	if ok && p.Type == "bool" {
		switch v {
		case "true", "yes":
			return "true"
		case "false", "no":
			return "false"
		}
	}
	if ok && v == "" && p.Type != "string" && p.Type != "unknown" {
		return `rosform.raw ""`
	}
	return nixString(v)
}

func writeEntryBody(b *strings.Builder, mi *menuInfo, e entry, indent string) {
	if e.find != nil {
		names := make([]string, 0, len(e.find))
		for n := range e.find {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			v := e.find[n]
			switch v {
			case "true", "false":
			default:
				v = nixString(v)
			}
			fmt.Fprintf(b, "%sfind.%s = %s;\n", indent, nixName(n), v)
		}
	}
	for _, a := range e.props {
		fmt.Fprintf(b, "%s%s = %s;\n", indent, nixName(a.Name), nixValue(mi, a.Name, a.Value))
	}
	for _, n := range e.unset {
		fmt.Fprintf(b, "%s%s = rosform.unset;\n", indent, nixName(n))
	}
}

// writeNix writes the module: one definition per singleton property, entry or ordered table.
func writeNix(outs []menuOut) string {
	var b strings.Builder
	b.WriteString("# A rosform router module written by rosform-import from the router's export (RouterOS 7.25).\n")
	b.WriteString("# Sensitive values (passwords, keys) are not exported and so not here; add them as needed.\n")
	b.WriteString("{rosform, ...}: {\n")
	for _, o := range outs {
		mi := o.info
		loc := nixPath(mi.location)
		switch mi.resource.Kind {
		case "singleton":
			for _, a := range o.entries[0].props {
				fmt.Fprintf(&b, "  %s.%s = %s;\n", loc, nixName(a.Name), nixValue(mi, a.Name, a.Value))
			}
			for _, n := range o.entries[0].unset {
				fmt.Fprintf(&b, "  %s.%s = rosform.unset;\n", loc, nixName(n))
			}
		case "table":
			fmt.Fprintf(&b, "  %s = [\n", loc)
			for _, e := range o.entries {
				b.WriteString("    {\n")
				writeEntryBody(&b, mi, e, "      ")
				b.WriteString("    }\n")
			}
			b.WriteString("  ];\n")
		default:
			for _, e := range o.entries {
				fmt.Fprintf(&b, "  %s.%s = {\n", loc, nixName(e.key))
				writeEntryBody(&b, mi, e, "    ")
				b.WriteString("  };\n")
			}
		}
	}
	b.WriteString("}\n")
	return b.String()
}
