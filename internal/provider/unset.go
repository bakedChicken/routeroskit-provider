package provider

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Unset properties. RouterOS tells a property that has no value from one that has its default:
// an export writes the first as "!name" (/ip dhcp-client add !dhcp-options ..., /interface
// wireguard peers add !client-listen-port ...), REST leaves it out of the item, and the console
// command "unset" makes a property so. The unset attribute of a resource or rule lists such
// properties by RouterOS name; they are managed: apply unsets each one the router prints, and a
// refresh that finds one printed drops it from state, so the plan shows the drift.

// unsetDescription documents the unset attribute.
const unsetDescription = "RouterOS names of properties that must have no value (an export's !name). " +
	"Apply unsets each one the router prints; a property listed here cannot also be set."

// unsetAttribute is the schema of the unset attribute.
func unsetAttribute(spec *menuSpec, key *prop) schema.SetAttribute {
	return schema.SetAttribute{
		ElementType: types.StringType,
		Optional:    true,
		Description: unsetDescription,
		Validators:  []validator.Set{unsetNames{spec: spec, key: key}},
	}
}

// unsetNames checks that the unset attribute names settable properties of the menu.
type unsetNames struct {
	spec *menuSpec
	key  *prop
}

func (u unsetNames) Description(context.Context) string {
	return "names settable properties of " + u.spec.Path
}

func (u unsetNames) MarkdownDescription(ctx context.Context) string { return u.Description(ctx) }

func (u unsetNames) ValidateSet(_ context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for _, e := range req.ConfigValue.Elements() {
		s, ok := e.(types.String)
		if !ok || s.IsUnknown() {
			continue
		}
		name := s.ValueString()
		ok = slices.ContainsFunc(u.spec.Props, func(p prop) bool {
			return p.Name == name && p.Settable && (u.key == nil || u.key.Name != name)
		})
		if !ok {
			resp.Diagnostics.AddAttributeError(req.Path, "Not a property that can be unset",
				fmt.Sprintf("%s is not a settable property of %s (unset takes RouterOS names, such as dhcp-options).", name, u.spec.Path))
		}
	}
}

// unsetOf returns the names of the unset attribute of v (configuration, plan or state), sorted;
// nil when it is null or unknown.
func unsetOf(v values) []string {
	set, ok := v["unset"].(types.Set)
	if !ok || set.IsNull() || set.IsUnknown() {
		return nil
	}
	var out []string
	for _, e := range set.Elements() {
		if s, ok := e.(types.String); ok && !s.IsNull() && !s.IsUnknown() {
			out = append(out, s.ValueString())
		}
	}
	sort.Strings(out)
	return out
}

// unsetValue is the unset attribute of v as a value of its type: null when v has none.
func unsetValue(v values) attr.Value {
	if set, ok := v["unset"].(types.Set); ok {
		return set
	}
	return types.SetNull(types.StringType)
}

// stringSet is a list of names as a set value.
func stringSet(names []string) types.Set {
	elems := make([]attr.Value, len(names))
	for i, n := range names {
		elems[i] = types.StringValue(n)
	}
	return types.SetValueMust(types.StringType, elems)
}

// refreshUnset is the unset attribute after a refresh: the names of prior that the router does
// not print. A name the router prints again leaves the set, so the plan unsets it again.
func refreshUnset(prior attr.Value, it client.Item) attr.Value {
	set, ok := prior.(types.Set)
	if !ok || set.IsNull() || set.IsUnknown() {
		return types.SetNull(types.StringType)
	}
	var keep []string
	for _, n := range unsetOf(values{"unset": set}) {
		if _, printed := it[n]; !printed {
			keep = append(keep, n)
		}
	}
	return stringSet(keep)
}

// unsetPrinted runs RouterOS's unset for every name of names that the item prints; id is empty
// for a singleton. It reports whether it unset anything.
func unsetPrinted(ctx context.Context, c *client.Client, menu, id string, names []string, it client.Item) (bool, error) {
	done := false
	for _, n := range names {
		if _, printed := it[n]; !printed {
			continue
		}
		args := map[string]string{"value-name": n}
		if id != "" {
			args["numbers"] = id
		}
		if err := c.Command(ctx, menu, "unset", args, nil); err != nil {
			return done, fmt.Errorf("unsetting %s: %w", n, err)
		}
		done = true
	}
	return done, nil
}

// conflictingUnset returns the names that cfg both sets and unsets.
func conflictingUnset(props []prop, cfg values) []string {
	var out []string
	for _, n := range unsetOf(cfg) {
		for _, p := range props {
			if p.Name == n && managed(cfg[p.Attr]) {
				out = append(out, n)
			}
		}
	}
	return out
}

func joinNames(names []string) string { return strings.Join(names, ", ") }
