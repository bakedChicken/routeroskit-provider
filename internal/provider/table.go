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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// tableResource manages a whole ordered menu (one with move, such as /ip/firewall/filter) as one
// ordered list of rules. Apply makes the router's static items equal the list, in its order:
// it removes items that are not in the list, sets changed ones, adds new ones and moves items
// until the order matches. Dynamic items are neither read nor touched.
//
// Built-in items (the template of /ip/ipsec/policy, the main VRF of /ip/vrf) are never added or
// removed. A rule with find selects one: apply sets its values and moves it into place like any
// other rule. Built-in items that no rule selects are left out of the table.
//
// Rules carry no id in the configuration, so a rule of the configuration is matched to a rule of
// the prior state (and through the private state to a router item) by content; see matchRules.
type tableResource struct {
	spec   *menuSpec
	client *client.Client
}

var (
	_ resource.ResourceWithConfigure      = (*tableResource)(nil)
	_ resource.ResourceWithImportState    = (*tableResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*tableResource)(nil)
	_ resource.ResourceWithValidateConfig = (*tableResource)(nil)
)

// ValidateConfig rejects a rule that both sets and unsets a property.
func (r *tableResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	rules, ok, d := rulesOf(ctx, req.Config)
	resp.Diagnostics.Append(d...)
	if !ok {
		return
	}
	for i, rule := range rules {
		if both := conflictingUnset(r.props(), rule); len(both) > 0 {
			resp.Diagnostics.AddAttributeError(path.Root("rules").AtListIndex(i).AtName("unset"), "Property set and unset",
				"The rule sets and unsets "+joinNames(both)+"; leave it out of one.")
		}
	}
}

// tablePrivate is the private state of a table: one entry per rule in state, in the same order.
type tablePrivate struct {
	Rules []rulePrivate `json:"rules"`
	// Hints come from a JSON import id, by RouterOS .id, for the first refresh after an import.
	Hints map[string]ruleHint `json:"hints,omitempty"`
}

// ruleHint says what an import id knows of a rule that the router cannot tell: the find that
// selects a built-in item, and the properties unset on purpose (an export's !name).
type ruleHint struct {
	Find  map[string]string `json:"find,omitempty"`
	Unset []string          `json:"unset,omitempty"`
}

type rulePrivate struct {
	ID  string `json:"id"`            // RouterOS .id of the item
	Raw raw    `json:"raw,omitempty"` // see raw
}

func (r *tableResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.spec.TypeName
}

func (r *tableResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if c, ok := req.ProviderData.(*client.Client); ok {
		r.client = c
	}
}

// props are the rule properties: the settable ones. Read-only properties (counters) are left
// out of tables, since they would change the rules list on every refresh.
func (r *tableResource) props() []prop { return r.spec.settable() }

func (r *tableResource) ruleType() types.ObjectType {
	typ := map[string]attr.Type{}
	for _, p := range r.props() {
		typ[p.Attr] = p.attrType()
	}
	typ["find"] = types.MapType{ElemType: types.StringType}
	typ["unset"] = types.SetType{ElemType: types.StringType}
	return types.ObjectType{AttrTypes: typ}
}

func (r *tableResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	rule := map[string]schema.Attribute{}
	for _, p := range r.props() {
		desc := "RouterOS property " + p.Name + "."
		if p.Bool {
			rule[p.Attr] = schema.BoolAttribute{Optional: true, Computed: true, Description: desc}
		} else {
			rule[p.Attr] = schema.StringAttribute{Optional: true, Computed: true, Sensitive: p.Sensitive, Description: desc, Validators: p.validators()}
		}
	}
	rule["find"] = schema.MapAttribute{
		ElementType: types.StringType,
		Optional:    true,
		Description: "Selects a built-in item (a default one, such as the template of /ip/ipsec/policy) by its properties, " +
			`such as {default = "true"}. The rule sets its values and its place; it is never added or removed.`,
	}
	rule["unset"] = unsetAttribute(r.spec, nil)
	resp.Schema = schema.Schema{
		Description: resourceDescription(r.spec),
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   idDescription(r.spec),
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"rules": schema.ListNestedAttribute{
				Required:     true,
				Description:  "The static items of " + r.spec.Path + ", in order.",
				NestedObject: schema.NestedAttributeObject{Attributes: rule},
			},
		},
	}
}

func (r *tableResource) checkClient(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Provider not configured", "The rosform provider has no router URL; set url in the provider block.")
		return false
	}
	return true
}

// rulesOf reads the rules attribute; ok is false when the list is unknown.
func rulesOf(ctx context.Context, g getter) (rules []values, ok bool, diags diag.Diagnostics) {
	var list types.List
	diags = g.(interface {
		GetAttribute(context.Context, path.Path, any) diag.Diagnostics
	}).GetAttribute(ctx, path.Root("rules"), &list)
	if diags.HasError() || list.IsUnknown() {
		return nil, false, diags
	}
	for _, e := range list.Elements() {
		obj, isObj := e.(types.Object)
		if !isObj || obj.IsUnknown() {
			return nil, false, diags
		}
		rules = append(rules, obj.Attributes())
	}
	return rules, true, diags
}

func (r *tableResource) rulesValue(rules []values) types.List {
	rt := r.ruleType()
	elems := make([]attr.Value, len(rules))
	for i, rule := range rules {
		elems[i] = types.ObjectValueMust(rt.AttrTypes, rule)
	}
	return types.ListValueMust(rt, elems)
}

// matchRules pairs each configured rule with a prior rule (index into prior) or -1 for a new one.
// A rule with find only matches a prior rule with the same find, a rule without find only one
// without.
//
//  1. Content: a prior rule matches when it has every value the configured rule sets. Rules that
//     set more properties are matched first, so a general rule does not take a specific rule's
//     partner; among equals, the first unused prior rule in order wins.
//  2. Comment: a configured rule still unmatched takes an unmatched prior rule with the same
//     comment (and the same create-only values); it is updated in place, keeping its counters.
//
// Everything else is new; unmatched prior rules are removed.
func matchRules(props []prop, cfg, prior []values) []int {
	match := make([]int, len(cfg))
	for i := range match {
		match[i] = -1
	}
	used := make([]bool, len(prior))
	setCount := func(v values) int {
		n := 0
		for _, p := range props {
			if managed(v[p.Attr]) {
				n++
			}
		}
		return n
	}
	order := make([]int, len(cfg))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return setCount(cfg[order[a]]) > setCount(cfg[order[b]]) })
	for _, i := range order {
		for j := range prior {
			if used[j] || !sameFind(cfg[i], prior[j]) || !covers(props, cfg[i], prior[j], func(prop) bool { return true }) {
				continue
			}
			match[i], used[j] = j, true
			break
		}
	}
	var comment *prop
	for k := range props {
		if props[k].Name == "comment" {
			comment = &props[k]
		}
	}
	if comment == nil {
		return match
	}
	for i := range cfg {
		c := cfg[i][comment.Attr]
		if match[i] >= 0 || !managed(c) || c.IsUnknown() {
			continue
		}
		for j := range prior {
			if used[j] || !sameFind(cfg[i], prior[j]) || !c.Equal(prior[j][comment.Attr]) || !covers(props, cfg[i], prior[j], func(p prop) bool { return p.CreateOnly }) {
				continue
			}
			match[i], used[j] = j, true
			break
		}
	}
	return match
}

// sameFind reports whether two rules have the same find, or neither has one.
func sameFind(a, b values) bool {
	fa, fb := findOf(a), findOf(b)
	if (fa == nil) != (fb == nil) || len(fa) != len(fb) {
		return false
	}
	for k, v := range fa {
		if w, ok := fb[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// covers reports whether prior has every value cfg sets, among the properties sel selects.
func covers(props []prop, cfg, prior values, sel func(prop) bool) bool {
	for _, p := range props {
		v := cfg[p.Attr]
		if !managed(v) || !sel(p) {
			continue
		}
		if v.IsUnknown() || !v.Equal(prior[p.Attr]) {
			return false
		}
	}
	return true
}

// ModifyPlan plans every rule property the configuration leaves out as the value of the matched
// prior rule, so leaving a property out never plans a change; for a new rule it is unknown until
// apply reads it back.
func (r *tableResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	cfg, ok, d := rulesOf(ctx, req.Config)
	resp.Diagnostics.Append(d...)
	if !ok || resp.Diagnostics.HasError() {
		return
	}
	var prior []values
	if !req.State.Raw.IsNull() {
		prior, _, d = rulesOf(ctx, req.State)
		resp.Diagnostics.Append(d...)
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("rules"), r.rulesValue(r.plannedRules(cfg, prior)))...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), r.spec.Path)...)
}

func (r *tableResource) plannedRules(cfg, prior []values) []values {
	match := matchRules(r.props(), cfg, prior)
	planned := make([]values, len(cfg))
	for i, rule := range cfg {
		out := values{}
		unset := unsetOf(rule)
		for _, p := range r.props() {
			switch v := rule[p.Attr]; {
			case slices.Contains(unset, p.Name):
				out[p.Attr] = p.null()
			case managed(v):
				out[p.Attr] = v
			case match[i] >= 0:
				out[p.Attr] = prior[match[i]][p.Attr]
			default:
				out[p.Attr] = p.unknown()
			}
		}
		out["find"] = findValue(rule)
		out["unset"] = unsetValue(rule)
		planned[i] = out
	}
	return planned
}

// list lists the items of the menu that are not dynamic, built-in ones included, in router order.
func (r *tableResource) list(ctx context.Context) ([]client.Item, error) {
	items, err := r.client.List(ctx, r.spec.Path)
	if err != nil {
		return nil, err
	}
	out := items[:0]
	for _, it := range items {
		if it["dynamic"] != "true" {
			out = append(out, it)
		}
	}
	return out, nil
}

// apply reconciles the router's table with the configured rules and returns the new rules state
// and private state.
func (r *tableResource) apply(ctx context.Context, cfg, plan, prior []values, priv tablePrivate) ([]values, tablePrivate, error) {
	props := r.props()
	match := matchRules(props, cfg, prior)
	items, err := r.list(ctx)
	if err != nil {
		return nil, priv, err
	}
	byID := map[string]client.Item{}
	for _, it := range items {
		byID[it.ID()] = it
	}

	ids := make([]string, len(cfg))
	keep := map[string]bool{}
	for i := range cfg {
		where := findOf(cfg[i])
		if where == nil {
			continue
		}
		var found []client.Item
		for _, it := range items {
			if !keep[it.ID()] && matchesWhere(it, where) {
				found = append(found, it)
			}
		}
		if len(found) != 1 {
			return nil, priv, fmt.Errorf("rule %d: find %s selects %d items of %s; it must select one", i+1, whereString(where), len(found), r.spec.Path)
		}
		ids[i] = found[0].ID()
		keep[ids[i]] = true
	}
	for i, j := range match {
		if ids[i] != "" || j < 0 || j >= len(priv.Rules) {
			continue
		}
		if id := priv.Rules[j].ID; byID[id] != nil && !keep[id] && !builtIn(byID[id]) {
			ids[i] = id
			keep[id] = true
		}
	}
	for _, it := range items {
		if !keep[it.ID()] && !builtIn(it) {
			if err := r.client.Remove(ctx, r.spec.Path, it.ID()); err != nil && !client.IsNotFound(err) {
				return nil, priv, err
			}
		}
	}
	for i := range cfg {
		args := routerArgs(props, cfg[i])
		if ids[i] == "" {
			added, err := r.client.Add(ctx, r.spec.Path, args)
			if err != nil {
				return nil, priv, fmt.Errorf("adding rule %d: %w", i+1, err)
			}
			if added.ID() == "" {
				return nil, priv, fmt.Errorf("adding rule %d: RouterOS returned no .id", i+1)
			}
			ids[i] = added.ID()
			continue
		}
		// Send only what differs: a value RouterOS prints as it did after the last apply that
		// set the same configured value counts as equal (protocol=6 prints as tcp).
		cur, j := byID[ids[i]], match[i]
		for _, p := range props {
			have, ok := toRouter(p.fromRouter(cur))
			same := ok && have == args[p.Name]
			if !same && j >= 0 && j < len(priv.Rules) && cfg[i][p.Attr].Equal(prior[j][p.Attr]) && priv.Rules[j].Raw.unchanged(p, cur) {
				same = true
			}
			if same || p.CreateOnly {
				delete(args, p.Name)
			}
		}
		if len(args) > 0 {
			if err := r.client.Set(ctx, r.spec.Path, ids[i], args); err != nil {
				return nil, priv, fmt.Errorf("setting rule %d: %w", i+1, err)
			}
		}
	}
	if err := r.reorder(ctx, ids); err != nil {
		return nil, priv, err
	}

	items, err = r.list(ctx)
	if err != nil {
		return nil, priv, err
	}
	byID = map[string]client.Item{}
	for _, it := range items {
		byID[it.ID()] = it
	}
	unsetAny := false
	for i := range cfg {
		if it, ok := byID[ids[i]]; ok {
			done, err := unsetPrinted(ctx, r.client, r.spec.Path, ids[i], unsetOf(cfg[i]), it)
			if err != nil {
				return nil, priv, fmt.Errorf("rule %d: %w", i+1, err)
			}
			unsetAny = unsetAny || done
		}
	}
	if unsetAny {
		if items, err = r.list(ctx); err != nil {
			return nil, priv, err
		}
		byID = map[string]client.Item{}
		for _, it := range items {
			byID[it.ID()] = it
		}
	}
	rules := make([]values, len(cfg))
	next := tablePrivate{Rules: make([]rulePrivate, len(cfg))}
	for i := range cfg {
		it, ok := byID[ids[i]]
		if !ok {
			return nil, priv, fmt.Errorf("rule %d (%s) vanished during apply", i+1, ids[i])
		}
		out := values{}
		for _, p := range props {
			if v := plan[i][p.Attr]; v != nil && !v.IsUnknown() {
				out[p.Attr] = v
			} else {
				out[p.Attr] = p.fromRouter(it)
			}
		}
		out["find"] = findValue(cfg[i])
		out["unset"] = unsetValue(cfg[i])
		rules[i] = out
		next.Rules[i] = rulePrivate{ID: ids[i], Raw: recordRaw(props, cfg[i], it)}
	}
	return rules, next, nil
}

// reorder moves items until the wanted items are in the order of ids. For each position from the
// top, the wanted item is moved in front of the wanted item that is there; items that are not
// wanted (built-in items no rule selects) stay where they are among them.
func (r *tableResource) reorder(ctx context.Context, ids []string) error {
	items, err := r.list(ctx)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var cur []string
	for _, it := range items {
		if want[it.ID()] {
			cur = append(cur, it.ID())
		}
	}
	if len(cur) != len(ids) {
		return fmt.Errorf("%s has %d of the %d wanted items", r.spec.Path, len(cur), len(ids))
	}
	for i, id := range ids {
		if cur[i] == id {
			continue
		}
		if err := r.client.Move(ctx, r.spec.Path, id, cur[i]); err != nil {
			return fmt.Errorf("moving %s before %s: %w", id, cur[i], err)
		}
		from := slices.Index(cur, id)
		cur = slices.Insert(slices.Delete(cur, from, from+1), i, id)
	}
	return nil
}

func (r *tableResource) write(ctx context.Context, cfgG, planG, stateG getter, privG privateGetter,
	state interface {
		SetAttribute(context.Context, path.Path, any) diag.Diagnostics
	}, private privateSetter, diags *diag.Diagnostics,
) {
	if !r.checkClient(diags) {
		return
	}
	cfg, _, d := rulesOf(ctx, cfgG)
	diags.Append(d...)
	plan, _, d := rulesOf(ctx, planG)
	diags.Append(d...)
	var prior []values
	var priv tablePrivate
	if stateG != nil {
		prior, _, d = rulesOf(ctx, stateG)
		diags.Append(d...)
		diags.Append(getPrivate(ctx, privG, &priv)...)
	}
	if diags.HasError() {
		return
	}
	if len(plan) != len(cfg) {
		diags.AddError("Planning "+r.spec.Path, "the planned rules do not match the configured rules")
		return
	}
	rules, next, err := r.apply(ctx, cfg, plan, prior, priv)
	if err != nil {
		diags.AddError("Applying "+r.spec.Path, err.Error())
		return
	}
	diags.Append(state.SetAttribute(ctx, path.Root("id"), r.spec.Path)...)
	diags.Append(state.SetAttribute(ctx, path.Root("rules"), r.rulesValue(rules))...)
	diags.Append(setPrivate(ctx, private, next)...)
}

func (r *tableResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Config, req.Plan, nil, nil, &resp.State, resp.Private, &resp.Diagnostics)
}

func (r *tableResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Config, req.Plan, req.State, req.Private, &resp.State, resp.Private, &resp.Diagnostics)
}

// Read lists the static items in router order. An item known from the private state (by .id, or,
// when ids changed, by the values recorded at the last apply) keeps the configured spelling of
// values RouterOS still prints as recorded; any other item enters state with all values the
// router prints, so the next plan removes it, or, after import, shows it.
func (r *tableResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.checkClient(&resp.Diagnostics) {
		return
	}
	prior, _, d := rulesOf(ctx, req.State)
	resp.Diagnostics.Append(d...)
	var priv tablePrivate
	resp.Diagnostics.Append(getPrivate(ctx, req.Private, &priv)...)
	if resp.Diagnostics.HasError() {
		return
	}
	items, err := r.list(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Reading "+r.spec.Path, err.Error())
		return
	}
	rules, next := r.readRules(items, prior, priv)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), r.spec.Path)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("rules"), r.rulesValue(rules))...)
	resp.Diagnostics.Append(setPrivate(ctx, resp.Private, next)...)
}

// readRules turns the items into the rules state; see Read. A built-in item enters the state
// only as a rule with find: the prior rule whose find selects it, or, after an import, the one
// the import id names.
func (r *tableResource) readRules(items []client.Item, prior []values, priv tablePrivate) ([]values, tablePrivate) {
	props := r.props()
	known := len(priv.Rules) == len(prior)
	used := make([]bool, len(prior))
	byID := map[string]int{}
	if known {
		for j, rp := range priv.Rules {
			byID[rp.ID] = j
		}
	}
	byFind := func(it client.Item) int {
		for j := range prior {
			if w := findOf(prior[j]); !used[j] && w != nil && matchesWhere(it, w) {
				return j
			}
		}
		return -1
	}
	find := func(it client.Item) int {
		if !known {
			return -1
		}
		if j, ok := byID[it.ID()]; ok && !used[j] && findOf(prior[j]) == nil {
			return j
		}
		for j, rp := range priv.Rules {
			if used[j] || len(rp.Raw) == 0 || findOf(prior[j]) != nil {
				continue
			}
			same := true
			for _, p := range props {
				if _, rec := rp.Raw[p.Name]; rec && !rp.Raw.unchanged(p, it) {
					same = false
					break
				}
			}
			if same {
				if _, idKnown := byID[it.ID()]; !idKnown {
					return j
				}
			}
		}
		return -1
	}
	rules := make([]values, 0, len(items))
	next := tablePrivate{Rules: make([]rulePrivate, 0, len(items))}
	for _, it := range items {
		j := byFind(it)
		hint, hinted := priv.Hints[it.ID()]
		switch {
		case j >= 0:
		case hinted && hint.Find != nil:
		case builtIn(it):
			continue // no rule selects it
		default:
			j = find(it)
		}
		out := values{}
		rp := rulePrivate{ID: it.ID()}
		if j >= 0 {
			used[j] = true
			if known {
				rp.Raw = priv.Rules[j].Raw
			}
		}
		for _, p := range props {
			if j >= 0 {
				out[p.Attr] = refresh(p, prior[j][p.Attr], rp.Raw, it)
			} else {
				out[p.Attr] = p.fromRouter(it)
			}
		}
		switch {
		case j >= 0:
			out["find"] = findValue(prior[j])
			out["unset"] = refreshUnset(prior[j]["unset"], it)
		case hinted:
			out["find"] = types.MapNull(types.StringType)
			if hint.Find != nil {
				out["find"] = stringMap(hint.Find)
			}
			out["unset"] = types.SetNull(types.StringType)
			if len(hint.Unset) > 0 {
				out["unset"] = refreshUnset(stringSet(hint.Unset), it)
			}
		default:
			out["find"] = types.MapNull(types.StringType)
			out["unset"] = types.SetNull(types.StringType)
		}
		rules = append(rules, out)
		next.Rules = append(next.Rules, rp)
	}
	return rules, next
}

// stringMap is a map of strings as a Terraform map value.
func stringMap(m map[string]string) types.Map {
	elems := map[string]attr.Value{}
	for k, v := range m {
		elems[k] = types.StringValue(v)
	}
	return types.MapValueMust(types.StringType, elems)
}

// Delete removes every static item but the built-in ones: the resource owns the whole table.
func (r *tableResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.checkClient(&resp.Diagnostics) {
		return
	}
	items, err := r.list(ctx)
	if err == nil {
		for _, it := range items {
			if builtIn(it) {
				continue
			}
			if err = r.client.Remove(ctx, r.spec.Path, it.ID()); err != nil && !client.IsNotFound(err) {
				break
			}
			err = nil
		}
	}
	if err != nil {
		resp.Diagnostics.AddError("Removing the rules of "+r.spec.Path, err.Error())
	}
}

// tableImportID is a JSON import id of a table: the menu path and, by RouterOS .id, what the
// router cannot tell of a rule: {"path": "/ip/ipsec/policy", "rules": {"*FFFFFF": {"find":
// {"default": "true"}}}}, {"path": "/interface/wireguard/peers", "rules": {"*1": {"unset":
// ["client-listen-port"]}}}.
type tableImportID struct {
	Path  string              `json:"path"`
	Rules map[string]ruleHint `json:"rules"`
}

// ImportState takes the menu path, with or without slashes at either end (/ip/firewall/filter),
// or a JSON object with the path and hints for rules (tableImportID).
func (r *tableResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := tableImportID{Path: req.ID}
	if strings.HasPrefix(strings.TrimSpace(req.ID), "{") {
		if err := json.Unmarshal([]byte(req.ID), &id); err != nil {
			resp.Diagnostics.AddError("Bad import id", "The JSON import id: "+err.Error())
			return
		}
	}
	if "/"+strings.Trim(id.Path, "/") != r.spec.Path {
		resp.Diagnostics.AddError("Bad import id", "Import "+r.spec.TypeName+" with the menu path "+r.spec.Path+".")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), r.spec.Path)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("rules"), r.rulesValue(nil))...)
	if len(id.Rules) > 0 {
		resp.Diagnostics.Append(setPrivate(ctx, resp.Private, tablePrivate{Hints: id.Rules})...)
	}
}
