package provider

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bakedChicken/rosform/internal/client"
	rosschema "github.com/bakedChicken/rosform/schema"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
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
	if addr.Kind != kindUnkeyed || addr.Key != nil {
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

// config builds item configuration values: every property null except those given.
func config(r *itemResource, kv ...string) values {
	cfg := values{"find": types.MapNull(types.StringType)}
	for _, p := range r.spec.Props {
		cfg[p.Attr] = p.null()
	}
	for i := 0; i < len(kv); i += 2 {
		cfg[kv[i]] = str(kv[i+1])
	}
	return cfg
}

func withFind(cfg values, kv ...string) values {
	m := map[string]attr.Value{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = str(kv[i+1])
	}
	cfg["find"] = types.MapValueMust(types.StringType, m)
	return cfg
}

func TestItemListResource(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.next = 0x10
	f.lists["/ip/pool"] = []client.Item{
		{".id": "*1", "name": "dyn", "ranges": "10.0.0.1", "dynamic": "true"},
	}
	r := &itemResource{spec: specByType(t, "ip_pool"), client: c}
	if r.spec.Kind != kindList || r.spec.Key.Name != "name" {
		t.Fatalf("ip_pool: %v %v", r.spec.Kind, r.spec.Key)
	}
	cfg := config(r, "name", "dyn", "ranges", "10.0.0.2-10.0.0.9")
	it, priv, err := r.apply(ctx, cfg, itemPrivate{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if it["ranges"] != "10.0.0.2-10.0.0.9" || it.ID() == "*1" {
		t.Fatalf("created %v (the dynamic item with the same name is not a candidate)", it)
	}
	if _, _, err := r.apply(ctx, cfg, itemPrivate{}, true); err == nil || !strings.Contains(err.Error(), "import") {
		t.Fatalf("second create: %v, want an exists error that points at import", err)
	}
	st := r.state(cfg, it)
	if st.Attributes()["id"].(types.String).ValueString() != "dyn" {
		t.Errorf("id = %v", st.Attributes()["id"])
	}

	// Drift on a managed value shows.
	f.mu.Lock()
	f.lists["/ip/pool"][1]["ranges"] = "10.0.0.3"
	f.mu.Unlock()
	cur, _ := r.locate(ctx, st.Attributes(), priv)
	if got := r.readItem(st.Attributes(), priv, cur).Attributes(); got["ranges"].(types.String).ValueString() != "10.0.0.3" {
		t.Errorf("read after drift: %v", got["ranges"])
	}
}

// TestItemBuiltIn: a built-in item of a named menu is adopted by create and left by destroy;
// find adopts and renames an item by another property.
func TestItemBuiltIn(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/interface/wifi"] = []client.Item{
		{".id": "*1", "name": "wifi1", "default-name": "wifi1", "dynamic": "false"},
		{".id": "*2", "name": "wifi2", "default-name": "wifi2", "dynamic": "false"},
	}
	r := &itemResource{spec: specByType(t, "interface_wifi"), client: c}
	if _, _, err := r.apply(ctx, config(r, "name", "wifi2", "comment", "b"), itemPrivate{}, true); err != nil {
		t.Fatalf("adopting a built-in item by name: %v", err)
	}
	cfg := withFind(config(r, "name", "wlan-5ghz", "comment", "a"), "default-name", "wifi1")
	it, priv, err := r.apply(ctx, cfg, itemPrivate{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if it.ID() != "*1" || it["name"] != "wlan-5ghz" {
		t.Fatalf("find adopted %v", it)
	}
	st := r.state(cfg, it).Attributes()
	if st["id"].(types.String).ValueString() != "wlan-5ghz" {
		t.Errorf("id = %v", st["id"])
	}
	// Import with find: the key comes from the router.
	imported := config(r)
	imported["find"] = st["find"]
	cur, err := r.locate(ctx, imported, itemPrivate{})
	if err != nil || cur.ID() != "*1" {
		t.Fatalf("locate by find: %v %v", cur, err)
	}
	if got := r.readItem(imported, itemPrivate{}, cur).Attributes(); got["name"].(types.String).ValueString() != "wlan-5ghz" {
		t.Errorf("imported key: %v", got["name"])
	}
	_ = priv
	if len(f.ids("/interface/wifi")) != 2 {
		t.Errorf("adoption added items: %v", f.ids("/interface/wifi"))
	}
}

// TestItemUnkeyed: an item without a name is found by its .id, and by its recorded values when
// the ids change (a reboot); an import finds it by the values of the import id.
func TestItemUnkeyed(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.next = 0x10
	f.lists["/ip/address"] = []client.Item{
		{".id": "*1", "address": "192.168.1.10/24", "interface": "ether1", "dynamic": "false"},
		{".id": "*2", "address": "10.9.9.9/24", "interface": "ether1", "dynamic": "true"},
	}
	r := &itemResource{spec: specByType(t, "ip_address"), client: c}
	if r.spec.Kind != kindUnkeyed || r.spec.Key != nil {
		t.Fatalf("ip_address: %v", r.spec.Kind)
	}
	cfg := config(r, "address", "10.0.0.1/24", "interface", "ether1")
	it, priv, err := r.apply(ctx, cfg, itemPrivate{}, true)
	if err != nil {
		t.Fatal(err)
	}
	st := r.state(cfg, it).Attributes()
	if st["id"].(types.String).ValueString() != it.ID() || priv.ID != it.ID() {
		t.Fatalf("id %v, private %v", st["id"], priv)
	}

	// Drift on the item itself: still the same item.
	f.mu.Lock()
	f.lists["/ip/address"][2]["interface"] = "ether2"
	f.mu.Unlock()
	cur, err := r.locate(ctx, st, priv)
	if err != nil || cur.ID() != priv.ID {
		t.Fatalf("after drift: %v %v", cur, err)
	}
	f.mu.Lock()
	f.lists["/ip/address"][2]["interface"] = "ether1"
	// Reboot: every id changes, and the item's old id now belongs to another item.
	for i, x := range f.lists["/ip/address"] {
		x[".id"] = fmt.Sprintf("*%X", 0x100+i)
	}
	f.lists["/ip/address"][0][".id"] = priv.ID
	f.mu.Unlock()
	cur, err = r.locate(ctx, st, priv)
	if err != nil || cur == nil || cur["address"] != "10.0.0.1/24" {
		t.Fatalf("after reboot: %v %v", cur, err)
	}

	// Update in place, then destroy.
	cfg2 := config(r, "address", "10.0.0.2/24", "interface", "ether1")
	it2, priv2, err := r.apply(ctx, cfg2, itemPrivate{Raw: priv.Raw}, false)
	if err != nil || it2.ID() != cur.ID() || it2["address"] != "10.0.0.2/24" {
		t.Fatalf("update: %v %v", it2, err)
	}

	// Import by values.
	id, err := parseImportID(`{"address": "192.168.1.10/24", "interface": "ether1"}`)
	if err != nil || id.Find != nil {
		t.Fatal(id, err)
	}
	mgmt, err := r.locate(ctx, config(r), itemPrivate{Where: id.Where})
	if err != nil || mgmt == nil || mgmt["address"] != "192.168.1.10/24" {
		t.Fatalf("import locate: %v %v", mgmt, err)
	}
	_ = priv2
}

func TestImportID(t *testing.T) {
	id, err := parseImportID(`{"find": {"default": true, "default-name": "wifi1"}}`)
	if err != nil || id.Find["default"] != "true" || id.Find["default-name"] != "wifi1" || len(id.Where) != 0 {
		t.Fatalf("%v %v", id, err)
	}
}

func TestItemFixedAndCreateOnly(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/ip/service"] = []client.Item{{".id": "*1", "name": "telnet", "port": "23", "disabled": "false"}}
	r := &itemResource{spec: specByType(t, "ip_service"), client: c}
	if r.spec.Kind != kindFixed {
		t.Fatalf("ip_service: %v", r.spec.Kind)
	}
	if _, _, err := r.apply(ctx, config(r, "name", "telnet", "port", "2323"), itemPrivate{}, true); err != nil {
		t.Fatal(err)
	}
	if f.lists["/ip/service"][0]["port"] != "2323" {
		t.Errorf("fixed item not adopted: %v", f.lists["/ip/service"][0])
	}
	if _, _, err := r.apply(ctx, config(r, "name", "ftp"), itemPrivate{}, true); err == nil {
		t.Error("adopting a missing fixed item succeeded")
	}

	// A create-only property is given to add, never to set.
	spec := &menuSpec{Path: "/x", TypeName: "x", Kind: kindUnkeyed, Props: []prop{
		{Name: "a", Attr: "a", Settable: true}, {Name: "b", Attr: "b", Settable: true, CreateOnly: true},
	}}
	f.lists["/x"] = nil
	x := &itemResource{spec: spec, client: c}
	_, priv, err := x.apply(ctx, values{"a": str("1"), "b": str("2")}, itemPrivate{}, true)
	if err != nil {
		t.Fatal(err)
	}
	f.log = nil
	if _, _, err := x.apply(ctx, values{"a": str("3"), "b": str("2")}, priv, false); err != nil {
		t.Fatal(err)
	}
	if f.lists["/x"][0]["a"] != "3" || f.lists["/x"][0]["b"] != "2" {
		t.Errorf("after set: %v", f.lists["/x"][0])
	}
}

func TestItemSingleton(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.singletons["/system/identity"] = client.Item{"name": "MikroTik"}
	r := &itemResource{spec: specByType(t, "system_identity"), client: c}
	it, _, err := r.apply(ctx, values{"name": str("r1")}, itemPrivate{}, true)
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

// TestFixedKeys: a fixed menu without name is keyed by the read-only property named after the
// menu; the other fixed menus without name get no resource, with a reason.
func TestFixedKeys(t *testing.T) {
	for typ, key := range map[string]string{"queue_interface": "interface", "system_resource_irq": "irq", "ip_service": "name", "interface_ethernet": "name"} {
		s := specByType(t, typ)
		if s.Kind != kindFixed || s.Key == nil || s.Key.Name != key || (key != "name" && s.Key.Settable) {
			t.Errorf("%s: kind %v key %+v, want fixed keyed by %s", typ, s.Kind, s.Key, key)
		}
	}
	sch, err := loadSchema(rosschema.RouterOS725)
	if err != nil {
		t.Fatal(err)
	}
	var none []string
	for i := range sch.Menus {
		m := &sch.Menus[i]
		if m.Kind != "fixed" {
			continue
		}
		if reason := NoResourceReason(m); reason != "" {
			none = append(none, m.Path+": "+reason)
		}
	}
	want := []string{
		"/ip/pool/used", "/ip/proxy/connections", "/ip/socks/connections", "/routing/isis/interface",
		"/routing/isis/lsp", "/routing/isis/neighbor", "/routing/ospf/neighbor", "/routing/route",
		"/system/script/job", "/tool/mac-server/sessions",
	}
	if len(none) != len(want) {
		t.Fatalf("fixed menus without a resource:\n%s", strings.Join(none, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(none[i], w+": ") {
			t.Errorf("fixed menu without a resource %q, want %s", none[i], w)
		}
	}
	if !strings.Contains(none[3], "settable interface") {
		t.Errorf("reason for /routing/isis/interface: %s", none[3])
	}
}

// TestItemFixedByKey: /queue/interface items are found by their interface; create adopts the
// item and sets its queue, import takes the interface.
func TestItemFixedByKey(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/queue/interface"] = []client.Item{
		{".id": "*1", "interface": "lo", "queue": "no-queue", "active-queue": "no-queue"},
		{".id": "*2", "interface": "ether1", "queue": "only-hardware-queue", "active-queue": "only-hardware-queue"},
	}
	r := &itemResource{spec: specByType(t, "queue_interface"), client: c}
	cfg := config(r, "interface", "ether1", "queue", "ethernet-default")
	it, _, err := r.apply(ctx, cfg, itemPrivate{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if it.ID() != "*2" || f.lists["/queue/interface"][1]["queue"] != "ethernet-default" || len(f.lists["/queue/interface"]) != 2 {
		t.Fatalf("adopted %v; router %v", it, f.lists["/queue/interface"])
	}
	if f.lists["/queue/interface"][1]["interface"] != "ether1" {
		t.Error("the read-only key was sent to set")
	}
	if id := r.state(cfg, it).Attributes()["id"].(types.String).ValueString(); id != "ether1" {
		t.Errorf("id = %q", id)
	}
	if _, _, err := r.apply(ctx, config(r, "interface", "ether9", "queue", "x"), itemPrivate{}, true); err == nil {
		t.Error("adopting a missing interface succeeded")
	}
}

// TestKeepReadOnly: on an update, read-only properties keep their state value when the update
// cannot change them, and are known after apply otherwise.
func TestKeepReadOnly(t *testing.T) {
	r := &itemResource{spec: specByType(t, "ip_address")}
	state := config(r, "address", "10.0.0.1/24", "interface", "ether1", "comment", "a", "actual_interface", "ether1", "invalid", "false")
	comment := config(r, "address", "10.0.0.1/24", "interface", "ether1", "comment", "b")
	moved := config(r, "address", "10.0.0.1/24", "interface", "ether2", "comment", "a")
	for _, c := range []struct {
		name string
		cfg  values
		keep bool
	}{
		{"actual-interface", comment, true},
		{"actual-interface", moved, false},
		{"dynamic", moved, true},
		{"invalid", config(r, "comment", "c"), true}, // nothing but the comment configured
	} {
		if got := (keepReadOnly{r.spec, c.name}).keep(c.cfg, state); got != c.keep {
			t.Errorf("%s: keep %v, want %v", c.name, got, c.keep)
		}
	}
}

// TestTableIDsChange: rules removed and added again outside tofu with the same values (new ids,
// as after an export, reset and import) are found again by the values recorded at the last
// apply: refresh changes nothing, and the next apply sets the new items, adding nothing.
func TestTableIDsChange(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/ip/firewall/filter"] = nil
	spec := specByType(t, "ip_firewall_filter")
	r := &tableResource{spec: spec, client: c}
	cfg := []values{
		rule(spec, "chain", "input", "action", "accept", "comment", "a"),
		rule(spec, "chain", "input", "action", "accept", "protocol", "tcp", "comment", "b"),
	}
	state, priv, err := r.apply(ctx, cfg, r.plannedRules(cfg, nil), nil, tablePrivate{})
	if err != nil {
		t.Fatal(err)
	}
	old := f.ids("/ip/firewall/filter")
	f.mu.Lock()
	for i, it := range f.lists["/ip/firewall/filter"] {
		it[".id"] = fmt.Sprintf("*%X", 0x100+i)
	}
	items := slices.Clone(f.lists["/ip/firewall/filter"])
	f.mu.Unlock()
	read, priv2 := r.readRules(items, state, priv)
	if !sameRules(read, state) || !sameRules(r.plannedRules(cfg, read), read) {
		t.Fatalf("refresh after the ids changed: %v", read)
	}
	if priv2.Rules[0].ID != "*100" || len(priv2.Rules[1].Raw) == 0 {
		t.Errorf("private state after refresh: %+v", priv2)
	}
	cfg2 := []values{cfg[0], rule(spec, "chain", "input", "action", "drop", "protocol", "tcp", "comment", "b")}
	f.log = nil
	if _, _, err := r.apply(ctx, cfg2, r.plannedRules(cfg2, read), read, priv2); err != nil {
		t.Fatal(err)
	}
	if got := f.ids("/ip/firewall/filter"); !slices.Equal(got, []string{"*100", "*101"}) || slices.Equal(got, old) {
		t.Errorf("ids after apply: %v", got)
	}
	for _, l := range f.log {
		if strings.HasPrefix(l, "PUT") || strings.HasPrefix(l, "DELETE") {
			t.Errorf("apply after the ids changed made %s", l)
		}
	}
}

// TestTableBuiltIn: a rule with find selects a built-in item of an ordered menu (the template of
// /ip/ipsec/policy): apply sets it and moves it into place, never adds or removes it; built-in
// items no rule selects stay out of the table; an import id's hints bring a built-in item in.
func TestTableBuiltIn(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.next = 0x10
	f.lists["/ip/ipsec/policy"] = []client.Item{
		{".id": "*FFFFFF", "default": "true", "template": "true", "dynamic": "false", "dst-address": "::/0", "src-address": "::/0", "group": "default"},
		{".id": "*1", "dynamic": "false", "dst-address": "10.9.0.0/16", "src-address": "10.8.0.0/16", "comment": "stray"},
	}
	spec := specByType(t, "ip_ipsec_policy")
	r := &tableResource{spec: spec, client: c}
	tmpl := withFind(rule(spec, "dst_address", "192.0.2.10/8", "src_address", "192.0.2.10/8"), "default", "true")
	p1 := rule(spec, "dst_address", "10.3.0.0/16", "src_address", "10.2.0.0/16", "action", "none", "comment", "p1")
	p1["find"] = types.MapNull(types.StringType)
	cfg := []values{p1, tmpl}
	state, priv, err := r.apply(ctx, cfg, r.plannedRules(cfg, nil), nil, tablePrivate{})
	if err != nil {
		t.Fatal(err)
	}
	items := f.lists["/ip/ipsec/policy"]
	if got := f.ids("/ip/ipsec/policy"); len(got) != 2 || got[1] != "*FFFFFF" || items[0]["comment"] != "p1" {
		t.Fatalf("router after apply: %v", items)
	}
	if items[1]["dst-address"] != "192.0.2.10/8" {
		t.Errorf("template not set: %v", items[1])
	}
	read, priv2 := r.readRules(slices.Clone(items), state, priv)
	if !sameRules(read, state) || !sameRules(r.plannedRules(cfg, read), read) {
		t.Fatalf("refresh: %v", read)
	}

	// Without the template rule the template is left alone and out of the table.
	cfg2 := []values{p1}
	state2, _, err := r.apply(ctx, cfg2, r.plannedRules(cfg2, read), read, priv2)
	if err != nil || len(state2) != 1 || len(f.ids("/ip/ipsec/policy")) != 2 {
		t.Fatalf("apply without the template: %v %v %v", state2, err, f.lists["/ip/ipsec/policy"])
	}
	if got, _ := r.readRules(slices.Clone(f.lists["/ip/ipsec/policy"]), nil, tablePrivate{}); len(got) != 1 {
		t.Errorf("an import without hints reads the template: %v", got)
	}

	// An import id's hint names the template's find.
	got, _ := r.readRules(slices.Clone(f.lists["/ip/ipsec/policy"]), nil, tablePrivate{Hints: map[string]ruleHint{"*FFFFFF": {Find: map[string]string{"default": "true"}}}})
	if len(got) != 2 || findOf(got[1])["default"] != "true" || got[1]["dst_address"].(types.String).ValueString() != "192.0.2.10/8" {
		t.Fatalf("import with hints: %v", got)
	}
	if !sameRules(r.plannedRules(cfg, got), got) {
		t.Errorf("plan after an import with hints is not empty")
	}

	// Destroy removes everything but the template.
	var resp resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{}, &resp)
	if resp.Diagnostics.HasError() || !slices.Equal(f.ids("/ip/ipsec/policy"), []string{"*FFFFFF"}) {
		t.Errorf("destroy: %v %v", resp.Diagnostics, f.ids("/ip/ipsec/policy"))
	}

	// A find that selects nothing fails.
	bad := []values{withFind(rule(spec), "default-name", "nope")}
	if _, _, err := r.apply(ctx, bad, r.plannedRules(bad, nil), nil, tablePrivate{}); err == nil || !strings.Contains(err.Error(), "selects 0 items") {
		t.Errorf("bad find: %v", err)
	}
}

// TestItemUnset: a property listed in unset is unset after add when RouterOS gives it a default,
// stays in state while the router prints none, and leaves state when the router prints one again.
func TestItemUnset(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/ip/dhcp-client"] = nil
	f.defaults = map[string]map[string]string{"/ip/dhcp-client": {"dhcp-options": "hostname,clientid"}}
	r := &itemResource{spec: specByType(t, "ip_dhcp_client"), client: c}
	cfg := config(r, "name", "c9", "interface", "ether1")
	cfg["unset"] = stringSet([]string{"dhcp-options"})
	it, priv, err := r.apply(ctx, cfg, itemPrivate{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, printed := it["dhcp-options"]; printed {
		t.Fatalf("dhcp-options not unset: %v", it)
	}
	st := r.state(cfg, it).Attributes()
	if got := unsetOf(st); !slices.Equal(got, []string{"dhcp-options"}) || !st["dhcp_options"].IsNull() {
		t.Errorf("state: unset %v, dhcp_options %v", got, st["dhcp_options"])
	}
	if got := unsetOf(r.readItem(st, priv, it).Attributes()); !slices.Equal(got, []string{"dhcp-options"}) {
		t.Errorf("refresh: unset %v", got)
	}
	// Set outside rosform: the refreshed unset no longer lists it, so the plan unsets it again.
	f.mu.Lock()
	f.lists["/ip/dhcp-client"][0]["dhcp-options"] = "hostname"
	f.mu.Unlock()
	cur, _ := r.locate(ctx, st, priv)
	read := r.readItem(st, priv, cur).Attributes()
	if got := unsetOf(read); len(got) != 0 || read["dhcp_options"].(types.String).ValueString() != "hostname" {
		t.Errorf("refresh after drift: unset %v, dhcp_options %v", got, read["dhcp_options"])
	}
	if _, _, err := r.apply(ctx, cfg, priv, false); err != nil {
		t.Fatal(err)
	}
	if _, printed := f.lists["/ip/dhcp-client"][0]["dhcp-options"]; printed {
		t.Errorf("update did not unset dhcp-options: %v", f.lists["/ip/dhcp-client"][0])
	}
	if both := conflictingUnset(r.spec.Props, config(r, "name", "c9", "dhcp_options", "hostname")); len(both) != 0 {
		t.Errorf("conflict without unset: %v", both)
	}
	cfg2 := config(r, "name", "c9", "dhcp_options", "hostname")
	cfg2["unset"] = stringSet([]string{"dhcp-options"})
	if both := conflictingUnset(r.spec.Props, cfg2); !slices.Equal(both, []string{"dhcp-options"}) {
		t.Errorf("conflict: %v", both)
	}
	id, err := parseImportID(`{"name": "c9", "unset": ["dhcp-options"]}`)
	if err != nil || !slices.Equal(id.Unset, []string{"dhcp-options"}) || id.Where["name"] != "c9" {
		t.Errorf("import id: %+v %v", id, err)
	}
}

// TestTableUnset: a rule's unset works like an item's, and a table import id names it by .id.
func TestTableUnset(t *testing.T) {
	ctx := context.Background()
	f, c := newFakeRouter(t)
	f.lists["/interface/wireguard/peers"] = nil
	f.defaults = map[string]map[string]string{"/interface/wireguard/peers": {"client-listen-port": "13231"}}
	spec := specByType(t, "interface_wireguard_peers")
	r := &tableResource{spec: spec, client: c}
	peer := rule(spec, "interface", "wg1", "public_key", "k1", "allowed_address", "10.6.0.2/32")
	peer["unset"] = stringSet([]string{"client-listen-port"})
	cfg := []values{peer}
	plan := r.plannedRules(cfg, nil)
	if !plan[0]["client_listen_port"].IsNull() {
		t.Errorf("planned client_listen_port: %v", plan[0]["client_listen_port"])
	}
	state, priv, err := r.apply(ctx, cfg, plan, nil, tablePrivate{})
	if err != nil {
		t.Fatal(err)
	}
	items := slices.Clone(f.lists["/interface/wireguard/peers"])
	if _, printed := items[0]["client-listen-port"]; printed {
		t.Fatalf("client-listen-port not unset: %v", items[0])
	}
	read, _ := r.readRules(items, state, priv)
	if !sameRules(read, state) || !sameRules(r.plannedRules(cfg, read), read) {
		t.Errorf("refresh: %v", read)
	}
	got, _ := r.readRules(items, nil, tablePrivate{Hints: map[string]ruleHint{items[0].ID(): {Unset: []string{"client-listen-port"}}}})
	if len(got) != 1 || !slices.Equal(unsetOf(got[0]), []string{"client-listen-port"}) || !sameRules(r.plannedRules(cfg, got), got) {
		t.Errorf("import with hints: %v", got)
	}
}
