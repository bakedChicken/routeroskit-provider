package provider

import (
	"context"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"

	rosschema "github.com/bakedChicken/rosform/internal/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// valueCheck checks a configured value against the schema type of its property, the way the Nix
// module does (module/types.nix), for the types the schema describes reliably:
//
//   - enum with two or more values: a member, or a member followed by "," or ":" (ipsec-policy
//     "in,ipsec", new-ttl "set:64"). Enums with one value are left alone: on a router with few
//     objects a reference (profile "default", switch "switch1") or an open value
//     (keepalive-timeout "disabled" or a duration) completes to one value.
//   - int: decimals in min..max and ranges n-m, comma-separated.
//
// Both accept the property's keywords and completions (protocol "tcp" on the int-typed protocol),
// a leading "!" where the property is negatable, and the empty value (which RouterOS takes as
// "none" and the module writes as rosform.raw ""). Strings, references and address types are not
// checked: RouterOS checks them on apply. Booleans are Terraform bools.
type valueCheck struct {
	prop      string
	typ       string
	values    []string
	words     []string
	min, max  *big.Int
	negatable bool
	splits    bool
}

// newCheck returns the check of a property, or nil when its type is not checked.
func newCheck(p *rosschema.Property) *valueCheck {
	switch {
	case p.Type == "enum" && len(p.Values) >= 2, p.Type == "int":
	default:
		return nil
	}
	c := &valueCheck{prop: p.Name, typ: p.Type, values: p.Values, negatable: p.Negatable, splits: p.Multiple || p.Type == "int"}
	c.words = append(c.words, p.Keywords...)
	c.words = append(c.words, syntaxWords(p.Syntax)...)
	c.words = append(c.words, p.Values...)
	c.words = append(c.words, p.Suggestions...) // never string or unknown here
	if p.Min != nil {
		c.min, _ = new(big.Int).SetString(string(*p.Min), 10)
	}
	if p.Max != nil {
		c.max, _ = new(big.Int).SetString(string(*p.Max), 10)
	}
	return c
}

var (
	plainWord = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	decimal   = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,17})$`)
	intRange  = regexp.MustCompile(`^(-?[0-9]+)-(-?[0-9]+)$`)
)

// syntaxWords are the bare words of syntax rows ("clamp-to-pmtu", "disabled | none").
func syntaxWords(rows []string) []string {
	var out []string
	for _, row := range rows {
		t := strings.TrimSpace(row)
		if strings.ContainsAny(t, ":([") {
			continue
		}
		for _, w := range strings.Split(t, "|") {
			if w = strings.TrimSpace(w); plainWord.MatchString(w) {
				out = append(out, w)
			}
		}
	}
	return out
}

func (c *valueCheck) inRange(s string) bool {
	if !decimal.MatchString(s) {
		return false
	}
	n, _ := new(big.Int).SetString(s, 10)
	return (c.min == nil || n.Cmp(c.min) >= 0) && (c.max == nil || n.Cmp(c.max) <= 0)
}

func (c *valueCheck) atomOK(s string) bool {
	if c.negatable {
		s = strings.TrimPrefix(s, "!")
	}
	if slices.Contains(c.words, s) {
		return true
	}
	switch c.typ {
	case "enum":
		for _, v := range c.values {
			if s == v || strings.HasPrefix(s, v+",") || strings.HasPrefix(s, v+":") {
				return true
			}
		}
		return false
	case "int":
		if c.inRange(s) {
			return true
		}
		m := intRange.FindStringSubmatch(s)
		return m != nil && c.inRange(m[1]) && c.inRange(m[2])
	}
	return true
}

// ok reports whether RouterOS can take v.
func (c *valueCheck) ok(v string) bool {
	if v == "" {
		return true
	}
	atoms := []string{v}
	if c.splits {
		atoms = strings.Split(v, ",")
	}
	for _, a := range atoms {
		if !c.atomOK(a) {
			return false
		}
	}
	return true
}

func (c *valueCheck) Description(context.Context) string {
	switch c.typ {
	case "enum":
		return "one of " + strings.Join(c.values, ", ")
	}
	d := "an integer"
	if c.min != nil && c.max != nil {
		d += fmt.Sprintf(" in %s..%s", c.min, c.max)
	}
	if c.splits {
		d += ", or a comma-separated list of integers and ranges n-m"
	}
	return d
}

func (c *valueCheck) MarkdownDescription(ctx context.Context) string { return c.Description(ctx) }

func (c *valueCheck) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if v := req.ConfigValue.ValueString(); !c.ok(v) {
		extra := ""
		if words := slices.DeleteFunc(slices.Clone(c.words), func(w string) bool { return slices.Contains(c.values, w) }); len(words) > 0 {
			if len(words) > 8 {
				words = append(words[:8], "...")
			}
			extra = "; or one of " + strings.Join(words, ", ")
		}
		if c.negatable {
			extra += "; may start with !"
		}
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid RouterOS value",
			fmt.Sprintf("%s=%q: RouterOS %s takes %s%s.", c.prop, v, c.prop, c.Description(ctx), extra))
	}
}

// validators returns the attribute validators of a property: its value check, if any.
func (p prop) validators() []validator.String {
	if p.check == nil {
		return nil
	}
	return []validator.String{p.check}
}
