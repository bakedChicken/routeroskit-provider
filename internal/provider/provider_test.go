package provider

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func specByType(t *testing.T, name string) *menuSpec {
	t.Helper()
	specs, err := embeddedSpecs()
	if err != nil {
		t.Fatal(err)
	}
	for i := range specs {
		if specs[i].TypeName == name {
			return &specs[i]
		}
	}
	t.Fatalf("no resource %s", name)
	return nil
}

func TestSpecsFromEmbeddedSchema(t *testing.T) {
	specs, err := embeddedSpecs()
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) < 300 {
		t.Fatalf("%d resources, want every keyed menu (> 300)", len(specs))
	}
	identity := specByType(t, "system_identity")
	if identity.Kind != kindSingleton || identity.Key != nil {
		t.Errorf("system_identity: %v", identity.Kind)
	}
	addr := specByType(t, "ip_address")
	if addr.Kind != kindList || addr.Key.Name != "comment" {
		t.Errorf("ip_address: kind %v key %v", addr.Kind, addr.Key)
	}
	if specByType(t, "interface_bridge").Key.Name != "name" {
		t.Error("interface_bridge is not keyed by name")
	}
	filter := specByType(t, "ip_firewall_filter")
	if filter.Kind != kindTable {
		t.Errorf("ip_firewall_filter: %v", filter.Kind)
	}
	var attrs []string
	for _, p := range filter.settable() {
		attrs = append(attrs, p.Attr)
	}
	for _, want := range []string{"chain", "action", "dst_port", "connection_state", "comment", "disabled"} {
		if !slices.Contains(attrs, want) {
			t.Errorf("ip_firewall_filter lacks %s", want)
		}
	}
	for _, p := range filter.settable() {
		if p.Name == "bytes" || p.Name == "dynamic" {
			t.Errorf("read-only %s is settable", p.Name)
		}
	}
}

func TestIdentifier(t *testing.T) {
	for in, want := range map[string]string{
		"dst-port": "dst_port", "802.3-sap": "p802_3_sap", "bgp.as-path": "bgp_as_path",
		"HTTPS": "https", `"download/extract failed"`: "download_extract_failed", "/ip/firewall/filter": "ip_firewall_filter",
	} {
		if got := identifier(in); got != want {
			t.Errorf("identifier(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestProviderSchemaIsValid serves the provider over the plugin protocol and asks for its
// schema: the framework validates every generated resource (attribute names, reserved names,
// plan modifiers).
func TestProviderSchemaIsValid(t *testing.T) {
	srv, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("%s: %s: %s", d.Severity, d.Summary, d.Detail)
	}
	for _, name := range []string{"rosform_system_identity", "rosform_ip_address", "rosform_ip_firewall_filter"} {
		if _, ok := resp.ResourceSchemas[name]; !ok {
			t.Errorf("no schema for %s", name)
		}
	}
	for name := range resp.ResourceSchemas {
		v, err := srv.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: name})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range v.Diagnostics {
			if d.Severity == tfprotov6.DiagnosticSeverityError && strings.Contains(d.Summary, "Invalid") {
				t.Errorf("%s: %s", name, d.Summary)
			}
		}
	}
}

func str(s string) attr.Value { return types.StringValue(s) }

// rule builds configured rule values: every settable property null except those given.
func rule(spec *menuSpec, kv ...string) values {
	v := values{}
	for _, p := range spec.settable() {
		v[p.Attr] = p.null()
	}
	for i := 0; i < len(kv); i += 2 {
		v[kv[i]] = str(kv[i+1])
	}
	return v
}

func TestMatchRules(t *testing.T) {
	spec := specByType(t, "ip_firewall_filter")
	props := spec.settable()
	prior := []values{
		rule(spec, "chain", "input", "action", "accept", "protocol", "tcp", "comment", "a"),
		rule(spec, "chain", "input", "action", "accept", "comment", "b"),
		rule(spec, "chain", "input", "action", "drop", "comment", "c"),
	}
	cfg := []values{
		rule(spec, "chain", "input", "action", "reject", "comment", "c"), // changed: matched by comment
		rule(spec, "chain", "input", "action", "accept"),                 // general: must not take a's place
		rule(spec, "chain", "input", "action", "accept", "protocol", "tcp"),
		rule(spec, "chain", "forward", "action", "accept"), // new
	}
	got := matchRules(props, cfg, prior)
	if want := []int{2, 1, 0, -1}; !slices.Equal(got, want) {
		t.Fatalf("matchRules = %v, want %v", got, want)
	}
}

func filterArgs(f *fakeRouter, ids []string) []string {
	var out []string
	for _, id := range ids {
		for _, it := range f.lists["/ip/firewall/filter"] {
			if it.ID() == id {
				out = append(out, it["comment"])
			}
		}
	}
	return out
}

func TestTableReconcile(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/ip/firewall/filter"] = []client.Item{
		{".id": "*100", "chain": "forward", "action": "passthrough", "dynamic": "true", "comment": "dynamic"},
		{".id": "*101", "chain": "input", "action": "accept", "dynamic": "false", "comment": "stray"},
	}
	f.normalise = func(_, prop, v string) string {
		if prop == "protocol" && v == "6" {
			return "tcp"
		}
		return v
	}
	spec := specByType(t, "ip_firewall_filter")
	r := &tableResource{spec: spec, client: c}

	cfg := []values{
		rule(spec, "chain", "input", "action", "accept", "protocol", "6", "dst_port", "22", "comment", "ssh"),
		rule(spec, "chain", "input", "action", "accept", "connection_state", "established,related", "comment", "est"),
		rule(spec, "chain", "input", "action", "drop", "comment", "drop"),
	}
	// Create.
	plan := r.plannedRules(cfg, nil)
	if !plan[0]["log_prefix"].IsUnknown() || plan[0]["chain"].(types.String).ValueString() != "input" {
		t.Fatalf("planned new rule: %v", plan[0])
	}
	state, priv, err := r.apply(ctx, cfg, plan, nil, tablePrivate{})
	if err != nil {
		t.Fatal(err)
	}
	ids := f.ids("/ip/firewall/filter")
	if got := filterArgs(f, ids); !slices.Equal(got, []string{"dynamic", "ssh", "est", "drop"}) {
		t.Fatalf("router after create: %v", got)
	}
	if state[0]["protocol"].(types.String).ValueString() != "6" {
		t.Errorf("state keeps the configured spelling: %v", state[0]["protocol"])
	}
	if !state[0]["disabled"].Equal(types.BoolValue(false)) {
		t.Errorf("unset disabled not read back: %v", state[0]["disabled"])
	}

	// Refresh: RouterOS prints protocol=tcp, as recorded; the state keeps "6". Nothing changes.
	f.mu.Lock()
	items := slices.Clone(f.lists["/ip/firewall/filter"])
	f.mu.Unlock()
	read, priv2 := r.readRules(items[1:], state, priv)
	for i := range state {
		for k, v := range state[i] {
			if !v.Equal(read[i][k]) {
				t.Errorf("refresh changed rule %d %s: %v -> %v", i, k, v, read[i][k])
			}
		}
	}
	if !sameRules(planOf(r, cfg, read), read) {
		t.Errorf("re-plan is not empty")
	}

	// Reorder: drop first, then ssh, then est. Only moves; ids stay.
	before := slices.Clone(f.ids("/ip/firewall/filter"))
	cfg2 := []values{cfg[2], cfg[0], cfg[1]}
	plan2 := r.plannedRules(cfg2, read)
	f.log = nil
	state2, priv3, err := r.apply(ctx, cfg2, plan2, read, priv2)
	if err != nil {
		t.Fatal(err)
	}
	after := f.ids("/ip/firewall/filter")
	if got := filterArgs(f, after); !slices.Equal(got, []string{"dynamic", "drop", "ssh", "est"}) {
		t.Fatalf("router after reorder: %v", got)
	}
	slices.Sort(before)
	sorted := slices.Clone(after)
	slices.Sort(sorted)
	if !slices.Equal(before, sorted) {
		t.Errorf("reorder replaced items: %v -> %v", before, after)
	}
	for _, l := range f.log {
		if strings.HasPrefix(l, "PUT") || strings.HasPrefix(l, "DELETE") || strings.HasPrefix(l, "PATCH") {
			t.Errorf("reorder made %s", l)
		}
	}
	if len(priv3.Rules) != 3 || state2[0]["comment"].(types.String).ValueString() != "drop" {
		t.Errorf("state after reorder: %v", state2)
	}

	// Change a rule (matched by comment, set in place), remove one, change outside: a stray rule
	// is removed.
	f.mu.Lock()
	f.lists["/ip/firewall/filter"] = append(f.lists["/ip/firewall/filter"], client.Item{".id": "*200", "chain": "input", "action": "accept", "dynamic": "false"})
	f.mu.Unlock()
	cfg3 := []values{rule(spec, "chain", "input", "action", "reject", "comment", "drop"), cfg[0]}
	dropID := after[1]
	f.log = nil
	if _, _, err := r.apply(ctx, cfg3, r.plannedRules(cfg3, state2), state2, priv3); err != nil {
		t.Fatal(err)
	}
	final := f.ids("/ip/firewall/filter")
	if got := filterArgs(f, final); !slices.Equal(got, []string{"dynamic", "drop", "ssh"}) {
		t.Fatalf("router after change: %v", got)
	}
	if final[1] != dropID || f.lists["/ip/firewall/filter"][1]["action"] != "reject" {
		t.Errorf("changed rule not set in place: %v %v", final, f.lists["/ip/firewall/filter"][1])
	}
}

func sameRules(a, b []values) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		for k, v := range a[i] {
			if !v.Equal(b[i][k]) {
				return false
			}
		}
	}
	return true
}

// planOf is the plan for cfg against prior.
func planOf(r *tableResource, cfg, prior []values) []values { return r.plannedRules(cfg, prior) }

func TestItemListResource(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/ip/address"] = []client.Item{
		{".id": "*1", "address": "192.168.1.10/24", "interface": "ether1", "dynamic": "false"},
		{".id": "*2", "address": "10.9.9.9/24", "interface": "ether1", "dynamic": "true", "comment": "a"},
	}
	r := &itemResource{spec: specByType(t, "ip_address"), client: c}
	cfg := values{}
	for _, p := range r.spec.Props {
		cfg[p.Attr] = p.null()
	}
	cfg["comment"] = str("a")
	cfg["address"] = str("10.0.0.1/24")
	cfg["interface"] = str("ether1")

	it, err := r.apply(ctx, cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	if it["address"] != "10.0.0.1/24" || it.ID() == "*2" {
		t.Fatalf("created %v (the dynamic item with the same comment is not a candidate)", it)
	}
	if _, err := r.apply(ctx, cfg, true); err == nil || !strings.Contains(err.Error(), "import") {
		t.Fatalf("second create: %v, want an exists error that points at import", err)
	}
	st := r.state(cfg, it)
	if st.Attributes()["id"].(types.String).ValueString() != "a" {
		t.Errorf("id = %v", st.Attributes()["id"])
	}

	// Drift on a managed value shows; an unmanaged value follows the router.
	priv := itemPrivate{Raw: recordRaw(r.spec.settable(), cfg, it)}
	f.mu.Lock()
	for _, x := range f.lists["/ip/address"] {
		if x["comment"] == "a" && x["dynamic"] == "false" {
			x["address"] = "10.0.0.2/24"
			x["network"] = "192.0.2.10"
		}
	}
	f.mu.Unlock()
	cur, _ := r.find(ctx, "a")
	got := r.readItem(st.Attributes(), priv, cur).Attributes()
	if got["address"].(types.String).ValueString() != "10.0.0.2/24" || got["network"].(types.String).ValueString() != "192.0.2.10" {
		t.Errorf("read after drift: address %v network %v", got["address"], got["network"])
	}

	// Import: only the key is known; read fills in the rest.
	imported := values{}
	for k := range got {
		imported[k] = types.StringNull()
	}
	imported["comment"] = str("a")
	imp := r.readItem(imported, itemPrivate{}, cur).Attributes()
	if imp["address"].(types.String).ValueString() != "10.0.0.2/24" || imp["id"].(types.String).ValueString() != "a" {
		t.Errorf("import read: %v", imp)
	}
}

func TestItemSingleton(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.singletons["/system/identity"] = client.Item{"name": "MikroTik"}
	r := &itemResource{spec: specByType(t, "system_identity"), client: c}
	it, err := r.apply(ctx, values{"name": str("r1")}, true)
	if err != nil || it["name"] != "r1" {
		t.Fatalf("apply = %v, %v", it, err)
	}
	if id := r.state(values{"name": str("r1")}, it).Attributes()["id"]; id.(types.String).ValueString() != "." {
		t.Errorf("id = %v", id)
	}
}

func TestRefreshKeepsSpelling(t *testing.T) {
	p := prop{Name: "timeout", Attr: "timeout"}
	cfg := values{"timeout": str("1d")}
	r := recordRaw([]prop{p}, cfg, client.Item{"timeout": "1d 00:00:00"})
	if v := refresh(p, str("1d"), r, client.Item{"timeout": "1d 00:00:00"}); v.(types.String).ValueString() != "1d" {
		t.Errorf("unchanged: %v", v)
	}
	if v := refresh(p, str("1d"), r, client.Item{"timeout": "2d 00:00:00"}); v.(types.String).ValueString() != "2d 00:00:00" {
		t.Errorf("drift: %v", v)
	}
	if v := refresh(p, str("1d"), r, client.Item{}); !v.IsNull() {
		t.Errorf("unset outside: %v", v)
	}
	w := prop{Name: "password", Attr: "password"}
	rw := recordRaw([]prop{w}, values{"password": str("s")}, client.Item{})
	if v := refresh(w, str("s"), rw, client.Item{}); v.(types.String).ValueString() != "s" {
		t.Errorf("write-only value lost: %v", v)
	}
}
