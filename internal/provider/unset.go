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

const unsetDescription = "RouterOS names of properties that must have no value (an export's !name). " +
	"Apply unsets each one the router prints; a property listed here cannot also be set."

func unsetAttribute(spec *menuSpec, key *prop) schema.SetAttribute {
	return schema.SetAttribute{
		ElementType: types.StringType,
		Optional:    true,
		Description: unsetDescription,
		Validators:  []validator.Set{unsetNames{spec: spec, key: key}},
	}
}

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

func unsetValue(v values) attr.Value {
	if set, ok := v["unset"].(types.Set); ok {
		return set
	}
	return types.SetNull(types.StringType)
}

func stringSet(names []string) types.Set {
	elems := make([]attr.Value, len(names))
	for i, n := range names {
		elems[i] = types.StringValue(n)
	}
	return types.SetValueMust(types.StringType, elems)
}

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
