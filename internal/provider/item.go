package provider

import (
	"context"
	"fmt"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// itemResource manages a singleton menu or one item of a list or fixed menu.
type itemResource struct {
	spec   *menuSpec
	client *client.Client
}

var (
	_ resource.ResourceWithConfigure   = (*itemResource)(nil)
	_ resource.ResourceWithImportState = (*itemResource)(nil)
)

// itemPrivate is the private state of an item resource.
type itemPrivate struct {
	Raw raw `json:"raw,omitempty"`
}

func (r *itemResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.spec.TypeName
}

func (r *itemResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c, ok := req.ProviderData.(*client.Client); ok {
		r.client = c
	}
}

func (r *itemResource) isKey(p prop) bool { return r.spec.Key != nil && r.spec.Key.Name == p.Name }

func (r *itemResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Computed:      true,
			Description:   idDescription(r.spec),
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	}
	for _, p := range r.spec.Props {
		attrs[p.Attr] = itemAttribute(p, r.isKey(p))
	}
	resp.Schema = schema.Schema{
		Description: resourceDescription(r.spec),
		Attributes:  attrs,
	}
}

func idDescription(s *menuSpec) string {
	switch s.Kind {
	case kindSingleton:
		return `Always ".".`
	case kindTable:
		return "The menu path, " + s.Path + "."
	}
	return "The key, the value of " + s.Key.Name + "."
}

func resourceDescription(s *menuSpec) string {
	d := fmt.Sprintf("RouterOS %s (%s).", s.Path, s.Kind)
	switch s.Kind {
	case kindSingleton:
		d += ` Destroy leaves the router's values as they are. Import with the id ".".`
	case kindList:
		d += fmt.Sprintf(" One item, identified by %s. Import with its %s.", s.Key.Name, s.Key.Name)
	case kindFixed:
		d += fmt.Sprintf(" One existing item, identified by %s: create adopts it, destroy leaves it. Import with its %s.", s.Key.Name, s.Key.Name)
	case kindTable:
		d += " The whole table as an ordered list of rules; dynamic rules are left alone. Import with the menu path."
	}
	return d + " Properties not set in the configuration are not managed: they show what the router has."
}

// itemAttribute is the schema of one property of an item resource. Settable properties are
// Optional and Computed: a property the configuration leaves out keeps the router's value (see
// keepUnset); read-only properties are Computed.
func itemAttribute(p prop, key bool) schema.Attribute {
	desc := "RouterOS property " + p.Name + "."
	switch {
	case key:
		return schema.StringAttribute{
			Required:      true,
			Description:   desc + " The key that identifies the item; changing it replaces the resource.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		}
	case !p.Settable && p.Bool:
		return schema.BoolAttribute{Computed: true, Description: desc + " Read-only."}
	case !p.Settable:
		return schema.StringAttribute{Computed: true, Sensitive: p.Sensitive, Description: desc + " Read-only."}
	case p.Bool:
		mods := []planmodifier.Bool{keepUnset{}}
		if p.CreateOnly {
			mods = append(mods, boolplanmodifier.RequiresReplaceIfConfigured())
		}
		return schema.BoolAttribute{Optional: true, Computed: true, Description: desc, PlanModifiers: mods}
	default:
		mods := []planmodifier.String{keepUnset{}}
		if p.CreateOnly {
			mods = append(mods, stringplanmodifier.RequiresReplaceIfConfigured())
		}
		return schema.StringAttribute{Optional: true, Computed: true, Sensitive: p.Sensitive, Description: desc, PlanModifiers: mods}
	}
}

// keepUnset plans the prior value for a property the configuration leaves out, so that leaving a
// property out never plans a change: rosform does not manage it.
type keepUnset struct{}

func (keepUnset) Description(context.Context) string {
	return "A property left out of the configuration keeps the value in state."
}

func (k keepUnset) MarkdownDescription(ctx context.Context) string { return k.Description(ctx) }

func (keepUnset) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || !req.ConfigValue.IsNull() {
		return
	}
	resp.PlanValue = req.StateValue
}

func (keepUnset) PlanModifyBool(_ context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if req.State.Raw.IsNull() || !req.ConfigValue.IsNull() {
		return
	}
	resp.PlanValue = req.StateValue
}

func (r *itemResource) checkClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Provider not configured", "The rosform provider has no router URL; set url in the provider block.")
		return false
	}
	return true
}

// find returns the singleton's values or the item whose key is keyVal; nil when there is none.
// Dynamic items of list menus are not candidates.
func (r *itemResource) find(ctx context.Context, keyVal string) (client.Item, error) {
	if r.spec.Kind == kindSingleton {
		return r.client.Get(ctx, r.spec.Path)
	}
	items, err := r.client.List(ctx, r.spec.Path)
	if err != nil {
		return nil, err
	}
	var found []client.Item
	for _, it := range items {
		if r.spec.Kind == kindList && it["dynamic"] == "true" {
			continue
		}
		if v, ok := it[r.spec.Key.Name]; ok && v == keyVal {
			found = append(found, it)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%d items of %s have %s=%q; the key must be unique", len(found), r.spec.Path, r.spec.Key.Name, keyVal)
}

func (r *itemResource) keyValue(v values) string {
	if r.spec.Kind == kindSingleton {
		return ""
	}
	s, _ := toRouter(v[r.spec.Key.Attr])
	return s
}

// apply writes the managed values of cfg and returns the item as RouterOS has it afterwards.
func (r *itemResource) apply(ctx context.Context, cfg values, create bool) (client.Item, error) {
	args := routerArgs(r.spec.settable(), cfg)
	key := r.keyValue(cfg)
	if r.spec.Kind == kindSingleton {
		if len(args) > 0 {
			if err := r.client.SetSingleton(ctx, r.spec.Path, args); err != nil {
				return nil, err
			}
		}
		return r.find(ctx, "")
	}
	it, err := r.find(ctx, key)
	if err != nil {
		return nil, err
	}
	switch {
	case it == nil && r.spec.Kind == kindList && create:
		if _, err := r.client.Add(ctx, r.spec.Path, args); err != nil {
			return nil, err
		}
	case it == nil:
		return nil, fmt.Errorf("no item of %s has %s=%q", r.spec.Path, r.spec.Key.Name, key)
	case r.spec.Kind == kindList && create:
		return nil, fmt.Errorf("an item of %s with %s=%q exists already; import it with its %s", r.spec.Path, r.spec.Key.Name, key, r.spec.Key.Name)
	default:
		if len(args) > 0 {
			if err := r.client.Set(ctx, r.spec.Path, it.ID(), args); err != nil {
				return nil, err
			}
		}
	}
	it, err = r.find(ctx, key)
	if err == nil && it == nil {
		err = fmt.Errorf("item of %s with %s=%q vanished after apply", r.spec.Path, r.spec.Key.Name, key)
	}
	return it, err
}

// state builds the state after an apply: planned values where the plan knows them, the router's
// values for the rest.
func (r *itemResource) state(plan values, it client.Item) types.Object {
	out := map[string]attr.Value{}
	for _, p := range r.spec.Props {
		if v, ok := plan[p.Attr]; ok && v != nil && !v.IsUnknown() {
			out[p.Attr] = v
		} else {
			out[p.Attr] = p.fromRouter(it)
		}
	}
	out["id"] = types.StringValue(r.id(plan))
	return types.ObjectValueMust(r.objectType(), out)
}

func (r *itemResource) id(v values) string {
	if r.spec.Kind == kindSingleton {
		return "."
	}
	return r.keyValue(v)
}

func (r *itemResource) objectType() map[string]attr.Type {
	typ := map[string]attr.Type{"id": types.StringType}
	for _, p := range r.spec.Props {
		typ[p.Attr] = p.attrType()
	}
	return typ
}

func (r *itemResource) write(ctx context.Context, cfgG, planG getter, create bool, state interface {
	Set(context.Context, any) diag.Diagnostics
}, private privateSetter, diags *diag.Diagnostics,
) {
	if !r.checkClient(diags) {
		return
	}
	cfg, d := readObject(ctx, cfgG)
	diags.Append(d...)
	plan, d := readObject(ctx, planG)
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	it, err := r.apply(ctx, cfg, create)
	if err != nil {
		diags.AddError("Applying "+r.spec.Path, err.Error())
		return
	}
	diags.Append(state.Set(ctx, r.state(plan, it))...)
	diags.Append(setPrivate(ctx, private, itemPrivate{Raw: recordRaw(r.spec.settable(), cfg, it)})...)
}

func (r *itemResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Config, req.Plan, true, &resp.State, resp.Private, &resp.Diagnostics)
}

func (r *itemResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Config, req.Plan, false, &resp.State, resp.Private, &resp.Diagnostics)
}

func (r *itemResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.checkClient(&resp.Diagnostics) {
		return
	}
	prior, d := readObject(ctx, req.State)
	resp.Diagnostics.Append(d...)
	var priv itemPrivate
	resp.Diagnostics.Append(getPrivate(ctx, req.Private, &priv)...)
	if resp.Diagnostics.HasError() {
		return
	}
	it, err := r.find(ctx, r.keyValue(prior))
	if err != nil {
		resp.Diagnostics.AddError("Reading "+r.spec.Path, err.Error())
		return
	}
	if it == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, r.readItem(prior, priv, it))...)
}

// readItem is the state Read stores for the item it: the key as before, settable properties
// through refresh, read-only ones as RouterOS prints them.
func (r *itemResource) readItem(prior values, priv itemPrivate, it client.Item) types.Object {
	out := map[string]attr.Value{"id": types.StringValue(r.id(prior))}
	for _, p := range r.spec.Props {
		switch {
		case r.isKey(p):
			out[p.Attr] = prior[p.Attr]
		case p.Settable:
			out[p.Attr] = refresh(p, prior[p.Attr], priv.Raw, it)
		default:
			out[p.Attr] = p.fromRouter(it)
		}
	}
	return types.ObjectValueMust(r.objectType(), out)
}

func (r *itemResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.spec.Kind != kindList {
		// Singletons and fixed items cannot be removed; destroy forgets them and leaves the router as it is.
		return
	}
	if !r.checkClient(&resp.Diagnostics) {
		return
	}
	prior, d := readObject(ctx, req.State)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	it, err := r.find(ctx, r.keyValue(prior))
	if err == nil && it != nil {
		err = r.client.Remove(ctx, r.spec.Path, it.ID())
		if client.IsNotFound(err) {
			err = nil
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Removing from "+r.spec.Path, err.Error())
	}
}

func (r *itemResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if r.spec.Kind == kindSingleton {
		if req.ID != "." {
			resp.Diagnostics.AddError("Bad import id", `Import a singleton menu with the id ".".`)
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), ".")...)
		return
	}
	if req.ID == "" {
		resp.Diagnostics.AddError("Bad import id", "Import with the value of "+r.spec.Key.Name+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(r.spec.Key.Attr), req.ID)...)
}
