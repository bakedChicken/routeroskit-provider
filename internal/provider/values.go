package provider

import (
	"context"
	"encoding/json"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type values map[string]attr.Value

func (p prop) attrType() attr.Type {
	if p.Bool {
		return types.BoolType
	}
	return types.StringType
}

func (p prop) null() attr.Value {
	if p.Bool {
		return types.BoolNull()
	}
	return types.StringNull()
}

func (p prop) unknown() attr.Value {
	if p.Bool {
		return types.BoolUnknown()
	}
	return types.StringUnknown()
}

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

func managed(v attr.Value) bool { return v != nil && !v.IsNull() }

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

func refresh(p prop, prior attr.Value, r raw, it client.Item) attr.Value {
	if prior != nil && !prior.IsUnknown() && r.unchanged(p, it) {
		return prior
	}
	return p.fromRouter(it)
}

func routerArgs(props []prop, cfg values) map[string]string {
	args := map[string]string{}
	for _, p := range props {
		if s, ok := toRouter(cfg[p.Attr]); ok {
			args[p.Name] = s
		}
	}
	return args
}

type getter interface {
	Get(ctx context.Context, target any) diag.Diagnostics
}

func readObject(ctx context.Context, g getter) (values, diag.Diagnostics) {
	var obj types.Object
	diags := g.Get(ctx, &obj)
	if diags.HasError() || obj.IsNull() || obj.IsUnknown() {
		return values{}, diags
	}
	return obj.Attributes(), diags
}

const privateKey = "rosform"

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
