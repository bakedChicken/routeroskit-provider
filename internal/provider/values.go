package provider

import (
	"context"
	"encoding/json"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// values maps Terraform attribute names to values: one resource, or one rule of a table.
type values map[string]attr.Value

// attrType is the Terraform type of a property.
func (p prop) attrType() attr.Type {
	if p.Bool {
		return types.BoolType
	}
	return types.StringType
}

// null is the property's null value.
func (p prop) null() attr.Value {
	if p.Bool {
		return types.BoolNull()
	}
	return types.StringNull()
}

// unknown is the property's unknown value.
func (p prop) unknown() attr.Value {
	if p.Bool {
		return types.BoolUnknown()
	}
	return types.StringUnknown()
}

// fromRouter turns what RouterOS printed into a Terraform value; a missing property is null.
// Booleans read true/yes and false/no; anything else in a boolean property is null.
func (p prop) fromRouter(it client.Item) attr.Value {
	v, ok := it[p.Name]
	if !ok {
		return p.null()
	}
	if p.Bool {
		switch v {
		case "true", "yes":
			return types.BoolValue(true)
		case "false", "no":
			return types.BoolValue(false)
		}
		return types.BoolNull()
	}
	return types.StringValue(v)
}

// toRouter turns a known, non-null Terraform value into what RouterOS takes; ok is false for
// null and unknown values (not managed).
func toRouter(v attr.Value) (s string, ok bool) {
	if v == nil || v.IsNull() || v.IsUnknown() {
		return "", false
	}
	switch v := v.(type) {
	case types.Bool:
		if v.ValueBool() {
			return "yes", true
		}
		return "no", true
	case types.String:
		return v.ValueString(), true
	}
	return "", false
}

// managed reports whether a value is set in the configuration (not null).
func managed(v attr.Value) bool { return v != nil && !v.IsNull() }

// raw records what RouterOS printed for each managed property right after an apply: property
// name to value, null when RouterOS did not print it. Read keeps the configured spelling of a
// value while RouterOS still prints what it printed then, so a value RouterOS normalises (a
// duration, an address) does not show up as a change; anything else RouterOS prints is drift.
type raw map[string]*string

func recordRaw(props []prop, cfg values, it client.Item) raw {
	r := raw{}
	for _, p := range props {
		if !managed(cfg[p.Attr]) {
			continue
		}
		if v, ok := it[p.Name]; ok {
			r[p.Name] = &v
		} else {
			r[p.Name] = nil
		}
	}
	return r
}

// unchanged reports whether RouterOS still prints what was recorded for property p.
func (r raw) unchanged(p prop, it client.Item) bool {
	rec, ok := r[p.Name]
	if !ok {
		return false
	}
	v, printed := it[p.Name]
	if rec == nil {
		return !printed
	}
	return printed && *rec == v
}

// refresh returns the value of p as read from RouterOS: the prior value while RouterOS prints
// what was recorded after the last apply, otherwise what RouterOS prints now.
func refresh(p prop, prior attr.Value, r raw, it client.Item) attr.Value {
	if prior != nil && !prior.IsUnknown() && r.unchanged(p, it) {
		return prior
	}
	return p.fromRouter(it)
}

// routerArgs collects the managed values of cfg as RouterOS arguments.
func routerArgs(props []prop, cfg values) map[string]string {
	args := map[string]string{}
	for _, p := range props {
		if s, ok := toRouter(cfg[p.Attr]); ok {
			args[p.Name] = s
		}
	}
	return args
}

// getter is tfsdk.Config, tfsdk.Plan and tfsdk.State.
type getter interface {
	Get(ctx context.Context, target any) diag.Diagnostics
}

// readObject reads a whole resource as attribute values.
func readObject(ctx context.Context, g getter) (values, diag.Diagnostics) {
	var obj types.Object
	diags := g.Get(ctx, &obj)
	if diags.HasError() || obj.IsNull() || obj.IsUnknown() {
		return values{}, diags
	}
	return obj.Attributes(), diags
}

// privateKey is the key under which resources keep their private data.
const privateKey = "rosform"

// privateGetter is the private state of a request.
type privateGetter interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateSetter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func getPrivate(ctx context.Context, p privateGetter, out any) diag.Diagnostics {
	if p == nil {
		return nil
	}
	b, diags := p.GetKey(ctx, privateKey)
	if diags.HasError() || len(b) == 0 {
		return diags
	}
	if err := json.Unmarshal(b, out); err != nil {
		diags.AddWarning("Ignoring unreadable private state", err.Error())
	}
	return diags
}

func setPrivate(ctx context.Context, p privateSetter, v any) diag.Diagnostics {
	b, err := json.Marshal(v)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Encoding private state", err.Error())
		return diags
	}
	return p.SetKey(ctx, privateKey, b)
}
