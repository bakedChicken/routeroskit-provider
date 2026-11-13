package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// itemResource manages a singleton menu, or one item of a list, fixed or unkeyed menu.
//
// An item is found
//   - by find, when the configuration sets it: the one item whose properties have the given
//     values. Such an item exists already (a default or built-in one): create adopts it and
//     destroy leaves it;
//   - else by its key (list and fixed menus: the name);
//   - else (unkeyed menus) by its RouterOS .id, kept in private state, and when that item is gone
//     or no longer has the recorded values while exactly one other item has them (the ids changed,
//     after a reboot), by the values recorded at the last apply or import.
type itemResource struct {
	spec   *menuSpec
	client *client.Client
}

var (
	_ resource.ResourceWithConfigure      = (*itemResource)(nil)
	_ resource.ResourceWithImportState    = (*itemResource)(nil)
	_ resource.ResourceWithValidateConfig = (*itemResource)(nil)
)

// itemPrivate is the private state of an item resource.
type itemPrivate struct {
	Raw raw `json:"raw,omitempty"`
	// ID is the RouterOS .id of an unkeyed item.
	ID string `json:"id,omitempty"`
	// Where are the values an imported unkeyed item was found by, until an apply records Raw.
	Where map[string]string `json:"where,omitempty"`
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

// hasFind reports whether the resource has the find attribute: every resource but singletons.
func (r *itemResource) hasFind() bool { return r.spec.Kind != kindSingleton }

func (r *itemResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Computed:      true,
			Description:   idDescription(r.spec),
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	}
	if r.hasFind() {
		attrs["find"] = schema.MapAttribute{
			ElementType: types.StringType,
			Optional:    true,
			Description: "Finds an item that exists already (a default or built-in one) by its properties, " +
				`such as {"default-name" = "wifi1"} or {default = "true"}. Create adopts it, destroy leaves it. ` +
				"Values are compared as RouterOS prints them (yes and true are equal); changing find replaces the resource.",
			PlanModifiers: []planmodifier.Map{mapplanmodifier.RequiresReplace()},
		}
	}
	for _, p := range r.spec.Props {
		attrs[p.Attr] = itemAttribute(r.spec, p, r.isKey(p))
	}
	attrs["unset"] = unsetAttribute(r.spec, r.spec.Key)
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
	case kindUnkeyed:
		return "The RouterOS .id of the item (it may change after a reboot)."
	}
	return "The key, the value of " + s.Key.Name + "."
}

func resourceDescription(s *menuSpec) string {
	d := fmt.Sprintf("RouterOS %s (%s).", s.Path, s.Kind)
	switch s.Kind {
	case kindSingleton:
		d += ` Destroy leaves the router's values as they are. Import with the id ".".`
	case kindList:
		d += fmt.Sprintf(" One item, identified by %s or by find. Import with its %s, or with a JSON object {\"find\": {...}}.", s.Key.Name, s.Key.Name)
	case kindFixed:
		d += fmt.Sprintf(" One existing item, identified by %s or by find: create adopts it, destroy leaves it. Import with its %s.", s.Key.Name, s.Key.Name)
	case kindUnkeyed:
		d += " One item, found by its values or by find. Import with a JSON object of the values that find it, such as " +
			`{"address": "192.0.2.1/24", "interface": "ether1"}, or {"find": {...}}.`
	case kindTable:
		d += " The whole table as an ordered list of rules; dynamic rules are left alone. Import with the menu path."
	}
	return d + " Properties not set in the configuration are not managed: they show what the router has."
}

// itemAttribute is the schema of one property of an item resource. Settable properties are
// Optional and Computed: a property the configuration leaves out keeps the router's value (see
// keepUnset); read-only properties are Computed, planned by keepReadOnly. The key is optional
// because find may identify the item instead; changing a configured key replaces the resource.
func itemAttribute(spec *menuSpec, p prop, key bool) schema.Attribute {
	desc := "RouterOS property " + p.Name + "."
	switch {
	case key:
		return schema.StringAttribute{
			Optional:      true,
			Computed:      true,
			Description:   desc + " The key that identifies the item unless find is set; changing it replaces the resource.",
			PlanModifiers: []planmodifier.String{keepUnset{p.Name}, stringplanmodifier.RequiresReplaceIfConfigured()},
		}
	case !p.Settable && p.Bool:
		return schema.BoolAttribute{Computed: true, Description: desc + " Read-only.", PlanModifiers: []planmodifier.Bool{keepReadOnly{spec, p.Name}}}
	case !p.Settable:
		return schema.StringAttribute{Computed: true, Sensitive: p.Sensitive, Description: desc + " Read-only.", PlanModifiers: []planmodifier.String{keepReadOnly{spec, p.Name}}}
	case p.Bool:
		mods := []planmodifier.Bool{keepUnset{p.Name}}
		if p.CreateOnly {
			mods = append(mods, boolplanmodifier.RequiresReplaceIfConfigured())
		}
		return schema.BoolAttribute{Optional: true, Computed: true, Description: desc, PlanModifiers: mods}
	default:
		mods := []planmodifier.String{keepUnset{p.Name}}
		if p.CreateOnly {
			mods = append(mods, stringplanmodifier.RequiresReplaceIfConfigured())
		}
		return schema.StringAttribute{Optional: true, Computed: true, Sensitive: p.Sensitive, Description: desc, PlanModifiers: mods, Validators: p.validators()}
	}
}

// keepUnset plans the prior value for a property the configuration leaves out, so that leaving a
// property out never plans a change: rosform does not manage it. A property the configuration
// lists in unset is planned to have no value.
type keepUnset struct{ name string }

func (keepUnset) Description(context.Context) string {
	return "A property left out of the configuration keeps the value in state; one listed in unset has none."
}

func (k keepUnset) MarkdownDescription(ctx context.Context) string { return k.Description(ctx) }

// unsetInConfig reports whether the configuration lists the property in unset.
func (k keepUnset) unsetInConfig(ctx context.Context, cfg tfsdk.Config) bool {
	var set types.Set
	if d := cfg.GetAttribute(ctx, path.Root("unset"), &set); d.HasError() {
		return false
	}
	return slices.Contains(unsetOf(values{"unset": set}), k.name)
}

func (k keepUnset) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	switch {
	case !req.ConfigValue.IsNull():
	case k.unsetInConfig(ctx, req.Config):
		resp.PlanValue = types.StringNull()
	case !req.State.Raw.IsNull():
		resp.PlanValue = req.StateValue
	}
}

func (k keepUnset) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	switch {
	case !req.ConfigValue.IsNull():
	case k.unsetInConfig(ctx, req.Config):
		resp.PlanValue = types.BoolNull()
	case !req.State.Raw.IsNull():
		resp.PlanValue = req.StateValue
	}
}

// keepReadOnly plans the value in state for a read-only property on an update that cannot change
// it, instead of "known after apply": always for the properties an item has for its lifetime
// (dynamic, default, builtin, default-name), and for every read-only property when the update
// sets only properties that change nothing else (comment). Apply then keeps the state's value
// (state takes known planned values), and the next refresh reads the router's.
type keepReadOnly struct {
	spec *menuSpec
	name string
}

// lifetimeProps are read-only properties fixed for an item's lifetime.
var lifetimeProps = []string{"dynamic", "default", "builtin", "default-name"}

// inertProps are settable properties whose change changes no other value of the item.
var inertProps = []string{"comment"}

func (keepReadOnly) Description(context.Context) string {
	return "A read-only property that the update cannot change keeps the value in state."
}

func (k keepReadOnly) MarkdownDescription(ctx context.Context) string { return k.Description(ctx) }

// keep reports whether the update from state to cfg leaves the property's value as it is.
func (k keepReadOnly) keep(cfg, state values) bool {
	if slices.Contains(lifetimeProps, k.name) {
		return true
	}
	for _, p := range k.spec.settable() {
		v := cfg[p.Attr]
		if !managed(v) || slices.Contains(inertProps, p.Name) {
			continue
		}
		if v.IsUnknown() || !v.Equal(state[p.Attr]) {
			return false
		}
	}
	return slices.Equal(unsetOf(cfg), unsetOf(state))
}

func (k keepReadOnly) plan(ctx context.Context, cfgG, stateG getter, planned attr.Value, stateRaw bool) bool {
	if !stateRaw || !planned.IsUnknown() {
		return false
	}
	cfg, d := readObject(ctx, cfgG)
	if d.HasError() {
		return false
	}
	state, d := readObject(ctx, stateG)
	return !d.HasError() && k.keep(cfg, state)
}

func (k keepReadOnly) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if k.plan(ctx, req.Config, req.State, req.PlanValue, !req.State.Raw.IsNull() && !req.Plan.Raw.IsNull()) {
		resp.PlanValue = req.StateValue
	}
}

func (k keepReadOnly) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if k.plan(ctx, req.Config, req.State, req.PlanValue, !req.State.Raw.IsNull() && !req.Plan.Raw.IsNull()) {
		resp.PlanValue = req.StateValue
	}
}

// ValidateConfig requires the key or find on list and fixed items, and no property both set and
// unset.
func (r *itemResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	cfg, d := readObject(ctx, req.Config)
	resp.Diagnostics.Append(d...)
	if both := conflictingUnset(r.spec.Props, cfg); len(both) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("unset"), "Property set and unset",
			"The configuration sets and unsets "+joinNames(both)+"; leave it out of one.")
	}
	if r.spec.Key == nil {
		return
	}
	k, f := cfg[r.spec.Key.Attr], cfg["find"]
	if (k == nil || k.IsNull()) && (f == nil || f.IsNull()) {
		resp.Diagnostics.AddAttributeError(path.Root(r.spec.Key.Attr), "Missing key",
			"Set "+r.spec.Key.Attr+", or find to adopt an item that exists already.")
	}
}

func (r *itemResource) checkClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Provider not configured", "The rosform provider has no router URL; set url in the provider block.")
		return false
	}
	return true
}

// builtIn reports whether an item is part of RouterOS rather than of the configuration: a
// default item, a built-in one, or a hardware interface. Built-in items are adopted, never
// added or removed.
func builtIn(it client.Item) bool {
	return it["default"] == "true" || it["builtin"] == "true" || it["default-name"] != ""
}

// sameValue compares a value RouterOS printed with a wanted one; yes/true and no/false are equal.
func sameValue(have, want string) bool {
	norm := func(s string) string {
		switch s {
		case "yes":
			return "true"
		case "no":
			return "false"
		}
		return s
	}
	return norm(have) == norm(want)
}

// matchesWhere reports whether the item has every value of where.
func matchesWhere(it client.Item, where map[string]string) bool {
	for k, v := range where {
		have, ok := it[k]
		if !ok || !sameValue(have, v) {
			return false
		}
	}
	return true
}

// findOf returns the find attribute of a configuration or state; nil when it is not set.
func findOf(v values) map[string]string {
	m, ok := v["find"].(types.Map)
	if !ok || m.IsNull() || m.IsUnknown() {
		return nil
	}
	out := map[string]string{}
	for k, e := range m.Elements() {
		if s, ok := e.(types.String); ok {
			out[k] = s.ValueString()
		}
	}
	return out
}

func whereString(where map[string]string) string {
	keys := make([]string, 0, len(where))
	for k := range where {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%s=%q", k, where[k])
	}
	return b.String()
}

// candidates lists the items an item resource may stand for: every item of the menu, without
// dynamic items unless find selects (built-in interface lists are dynamic).
func (r *itemResource) candidates(ctx context.Context, withDynamic bool) ([]client.Item, error) {
	items, err := r.client.List(ctx, r.spec.Path)
	if err != nil {
		return nil, err
	}
	out := items[:0]
	for _, it := range items {
		if withDynamic || r.spec.Kind == kindFixed || it["dynamic"] != "true" {
			out = append(out, it)
		}
	}
	return out, nil
}

// locate returns the item a resource stands for, or nil when there is none. v holds the key and
// find (configuration or state); priv locates unkeyed items.
func (r *itemResource) locate(ctx context.Context, v values, priv itemPrivate) (client.Item, error) {
	if r.spec.Kind == kindSingleton {
		return r.client.Get(ctx, r.spec.Path)
	}
	if where := findOf(v); where != nil {
		items, err := r.candidates(ctx, true)
		if err != nil {
			return nil, err
		}
		return r.one(items, func(it client.Item) bool { return matchesWhere(it, where) }, "find "+whereString(where))
	}
	items, err := r.candidates(ctx, false)
	if err != nil {
		return nil, err
	}
	if r.spec.Key != nil {
		key := r.keyValue(v)
		return r.one(items, func(it client.Item) bool { v, ok := it[r.spec.Key.Name]; return ok && v == key },
			fmt.Sprintf("%s=%q", r.spec.Key.Name, key))
	}
	// Unkeyed: by .id, checked against the recorded values; else by the recorded values.
	recorded := func(it client.Item) bool {
		if len(priv.Raw) > 0 {
			for name := range priv.Raw {
				if !priv.Raw.unchanged(prop{Name: name}, it) {
					return false
				}
			}
			return true
		}
		return len(priv.Where) > 0 && matchesWhere(it, priv.Where)
	}
	var byID client.Item
	var others []client.Item
	for _, it := range items {
		switch {
		case priv.ID != "" && it.ID() == priv.ID:
			byID = it
		case recorded(it):
			others = append(others, it)
		}
	}
	switch {
	case byID != nil && (recorded(byID) || len(others) != 1):
		return byID, nil // the item, possibly with values changed outside rosform
	case len(others) == 1:
		return others[0], nil // the ids changed (a reboot)
	case len(others) > 1:
		return nil, fmt.Errorf("%d items of %s have the recorded values; set comment or another value to tell them apart", len(others), r.spec.Path)
	}
	return nil, nil
}

func (r *itemResource) one(items []client.Item, ok func(client.Item) bool, what string) (client.Item, error) {
	var found []client.Item
	for _, it := range items {
		if ok(it) {
			found = append(found, it)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%d items of %s have %s; it must select one", len(found), r.spec.Path, what)
}

func (r *itemResource) keyValue(v values) string {
	if r.spec.Key == nil {
		return ""
	}
	s, _ := toRouter(v[r.spec.Key.Attr])
	return s
}

// setArgs are the managed values an existing item is set to: create-only properties cannot be
// given to set (changing one replaces the resource), and an empty name is never sent.
func (r *itemResource) setArgs(cfg values) map[string]string {
	args := routerArgs(r.spec.settable(), cfg)
	for _, p := range r.spec.Props {
		if p.CreateOnly {
			delete(args, p.Name)
		}
	}
	return args
}

// apply writes the managed values of cfg and returns the item as RouterOS has it afterwards, with
// the private state that finds it again.
func (r *itemResource) apply(ctx context.Context, cfg values, priv itemPrivate, create bool) (client.Item, itemPrivate, error) {
	if r.spec.Kind == kindSingleton {
		if args := routerArgs(r.spec.settable(), cfg); len(args) > 0 {
			if err := r.client.SetSingleton(ctx, r.spec.Path, args); err != nil {
				return nil, priv, err
			}
		}
		it, err := r.client.Get(ctx, r.spec.Path)
		if err != nil {
			return nil, priv, err
		}
		if done, err := unsetPrinted(ctx, r.client, r.spec.Path, "", unsetOf(cfg), it); err != nil {
			return nil, priv, err
		} else if done {
			if it, err = r.client.Get(ctx, r.spec.Path); err != nil {
				return nil, priv, err
			}
		}
		return it, itemPrivate{Raw: recordRaw(r.spec.settable(), cfg, it)}, nil
	}
	find := findOf(cfg)
	var it client.Item
	var err error
	if create && find == nil && r.spec.Kind == kindUnkeyed {
		it = nil
	} else {
		it, err = r.locate(ctx, cfg, priv)
		if err != nil {
			return nil, priv, err
		}
	}
	what := r.spec.Path
	if find != nil {
		what += " with " + whereString(find)
	} else if r.spec.Key != nil {
		what += fmt.Sprintf(" with %s=%q", r.spec.Key.Name, r.keyValue(cfg))
	}
	switch {
	case it == nil && create && find == nil && r.spec.Kind != kindFixed:
		added, err := r.client.Add(ctx, r.spec.Path, routerArgs(r.spec.settable(), cfg))
		if err != nil {
			return nil, priv, err
		}
		priv.ID = added.ID()
	case it == nil:
		return nil, priv, fmt.Errorf("no item of %s", what)
	case create && find == nil && r.spec.Kind == kindList && !builtIn(it):
		return nil, priv, fmt.Errorf("an item of %s exists already; import it with its %s", what, r.spec.Key.Name)
	default:
		if args := r.setArgs(cfg); len(args) > 0 {
			if err := r.client.Set(ctx, r.spec.Path, it.ID(), args); err != nil {
				return nil, priv, err
			}
		}
		priv.ID = it.ID()
	}
	if r.spec.Kind == kindUnkeyed && find == nil {
		it, err = r.client.GetItem(ctx, r.spec.Path, priv.ID)
	} else {
		it, err = r.locate(ctx, cfg, priv)
		if err == nil && it == nil {
			err = fmt.Errorf("item of %s vanished after apply", what)
		}
	}
	if err != nil {
		return nil, priv, err
	}
	if done, err := unsetPrinted(ctx, r.client, r.spec.Path, it.ID(), unsetOf(cfg), it); err != nil {
		return nil, priv, err
	} else if done {
		if it, err = r.client.GetItem(ctx, r.spec.Path, it.ID()); err != nil {
			return nil, priv, err
		}
	}
	return it, itemPrivate{Raw: recordRaw(r.spec.settable(), cfg, it), ID: it.ID()}, nil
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
	if r.hasFind() {
		out["find"] = findValue(plan)
	}
	out["unset"] = unsetValue(plan)
	out["id"] = types.StringValue(r.id(out, it))
	return types.ObjectValueMust(r.objectType(), out)
}

func findValue(v values) attr.Value {
	if f, ok := v["find"].(types.Map); ok {
		return f
	}
	return types.MapNull(types.StringType)
}

func (r *itemResource) id(v values, it client.Item) string {
	switch r.spec.Kind {
	case kindSingleton:
		return "."
	case kindUnkeyed:
		return it.ID()
	}
	return r.keyValue(v)
}

func (r *itemResource) objectType() map[string]attr.Type {
	typ := map[string]attr.Type{"id": types.StringType, "unset": types.SetType{ElemType: types.StringType}}
	if r.hasFind() {
		typ["find"] = types.MapType{ElemType: types.StringType}
	}
	for _, p := range r.spec.Props {
		typ[p.Attr] = p.attrType()
	}
	return typ
}

func (r *itemResource) write(ctx context.Context, cfgG, planG getter, privG privateGetter, create bool, state interface {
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
	var priv itemPrivate
	if privG != nil {
		diags.Append(getPrivate(ctx, privG, &priv)...)
	}
	if diags.HasError() {
		return
	}
	it, next, err := r.apply(ctx, cfg, priv, create)
	if err != nil {
		diags.AddError("Applying "+r.spec.Path, err.Error())
		return
	}
	diags.Append(state.Set(ctx, r.state(plan, it))...)
	diags.Append(setPrivate(ctx, private, next)...)
}

func (r *itemResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Config, req.Plan, nil, true, &resp.State, resp.Private, &resp.Diagnostics)
}

func (r *itemResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Config, req.Plan, req.Private, false, &resp.State, resp.Private, &resp.Diagnostics)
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
	it, err := r.locate(ctx, prior, priv)
	if err != nil {
		resp.Diagnostics.AddError("Reading "+r.spec.Path, err.Error())
		return
	}
	if it == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, r.readItem(prior, priv, it))...)
	if r.spec.Kind == kindUnkeyed && it.ID() != priv.ID {
		priv.ID = it.ID()
		resp.Diagnostics.Append(setPrivate(ctx, resp.Private, priv)...)
	}
}

// readItem is the state Read stores for the item it: the key as before (from the router when
// find identifies the item), settable properties through refresh, read-only ones as RouterOS
// prints them.
func (r *itemResource) readItem(prior values, priv itemPrivate, it client.Item) types.Object {
	out := map[string]attr.Value{}
	byFind := findOf(prior) != nil
	for _, p := range r.spec.Props {
		switch {
		case r.isKey(p) && !byFind && prior[p.Attr] != nil && !prior[p.Attr].IsNull():
			out[p.Attr] = prior[p.Attr]
		case p.Settable || r.isKey(p):
			out[p.Attr] = refresh(p, prior[p.Attr], priv.Raw, it)
		default:
			out[p.Attr] = p.fromRouter(it)
		}
	}
	if r.hasFind() {
		out["find"] = findValue(prior)
	}
	out["unset"] = refreshUnset(prior["unset"], it)
	out["id"] = types.StringValue(r.id(out, it))
	return types.ObjectValueMust(r.objectType(), out)
}

func (r *itemResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.spec.Kind != kindList && r.spec.Kind != kindUnkeyed {
		// Singletons and fixed items cannot be removed; destroy forgets them and leaves the router as it is.
		return
	}
	if !r.checkClient(&resp.Diagnostics) {
		return
	}
	prior, d := readObject(ctx, req.State)
	resp.Diagnostics.Append(d...)
	var priv itemPrivate
	resp.Diagnostics.Append(getPrivate(ctx, req.Private, &priv)...)
	if resp.Diagnostics.HasError() || findOf(prior) != nil {
		return // adopted items stay
	}
	it, err := r.locate(ctx, prior, priv)
	if err == nil && it != nil && !builtIn(it) {
		err = r.client.Remove(ctx, r.spec.Path, it.ID())
		if client.IsNotFound(err) {
			err = nil
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Removing from "+r.spec.Path, err.Error())
	}
}

// importID is an import id given as a JSON object: find, or the key of a keyed menu, or for
// unkeyed menus the values that find the item; and unset, the properties that have no value.
type importID struct {
	Find  map[string]string
	Where map[string]string
	Unset []string
}

func parseImportID(id string) (importID, error) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(id), &raw); err != nil {
		return importID{}, err
	}
	str := func(v any) string {
		switch v := v.(type) {
		case string:
			return v
		case bool:
			if v {
				return "true"
			}
			return "false"
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	out := importID{Where: map[string]string{}}
	for k, v := range raw {
		if k == "unset" {
			names, ok := v.([]any)
			if !ok {
				return out, fmt.Errorf("unset must be a list of property names")
			}
			for _, n := range names {
				s, ok := n.(string)
				if !ok {
					return out, fmt.Errorf("unset must be a list of property names")
				}
				out.Unset = append(out.Unset, s)
			}
			sort.Strings(out.Unset)
			continue
		}
		if k == "find" {
			m, ok := v.(map[string]any)
			if !ok {
				return out, fmt.Errorf("find must be an object")
			}
			out.Find = map[string]string{}
			for fk, fv := range m {
				out.Find[fk] = str(fv)
			}
			continue
		}
		out.Where[k] = str(v)
	}
	return out, nil
}

func (r *itemResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var id importID
	isJSON := strings.HasPrefix(strings.TrimSpace(req.ID), "{")
	if isJSON {
		var err error
		if id, err = parseImportID(req.ID); err != nil {
			resp.Diagnostics.AddError("Bad import id", "The JSON import id: "+err.Error())
			return
		}
		if len(id.Unset) > 0 {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("unset"), id.Unset)...)
		}
	}
	if r.spec.Kind == kindSingleton {
		if (!isJSON && req.ID != ".") || (isJSON && (id.Find != nil || len(id.Where) > 0)) {
			resp.Diagnostics.AddError("Bad import id", `Import a singleton menu with the id ".", or {"unset": [...]}.`)
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), ".")...)
		return
	}
	if isJSON && id.Find == nil && r.spec.Key != nil && len(id.Where) == 1 && id.Where[r.spec.Key.Name] != "" {
		// {"name": "client1", "unset": [...]}: the key.
		key := id.Where[r.spec.Key.Name]
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), key)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(r.spec.Key.Attr), key)...)
		return
	}
	if isJSON {
		if id.Find != nil {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("find"), id.Find)...)
		}
		switch {
		case id.Find == nil && r.spec.Kind != kindUnkeyed:
			resp.Diagnostics.AddError("Bad import id", "Import with the "+r.spec.Key.Name+", or a JSON object with find or the "+r.spec.Key.Name+".")
			return
		case len(id.Where) > 0 && (id.Find != nil || r.spec.Kind != kindUnkeyed):
			resp.Diagnostics.AddError("Bad import id", "A JSON import id holds either find or the values of an unkeyed item, not both.")
			return
		case id.Find == nil && len(id.Where) == 0:
			resp.Diagnostics.AddError("Bad import id", "The JSON import id selects no item.")
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
		if len(id.Where) > 0 {
			resp.Diagnostics.Append(setPrivate(ctx, resp.Private, itemPrivate{Where: id.Where})...)
		}
		return
	}
	if r.spec.Kind == kindUnkeyed {
		resp.Diagnostics.AddError("Bad import id", `Import an unkeyed item with a JSON object of its values, such as {"address": "192.0.2.1/24"}.`)
		return
	}
	if req.ID == "" {
		resp.Diagnostics.AddError("Bad import id", "Import with the value of "+r.spec.Key.Name+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(r.spec.Key.Attr), req.ID)...)
}
