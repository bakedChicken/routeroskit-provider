package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/bakedChicken/rosform/internal/provider"
	rosschema "github.com/bakedChicken/rosform/internal/schema"
	embedded "github.com/bakedChicken/rosform/schema"
)

// Import is one OpenTofu import block.
type Import struct {
	To string `json:"to"`
	ID string `json:"id"`
}

// Result is what Run writes.
type Result struct {
	// Nix is the router's configuration as a rosform module.
	Nix string
	// Imports are the import blocks that adopt every item of Nix into OpenTofu state.
	Imports []Import
	// Menus lists every menu of the export with what happened to it: imported, or skipped and why.
	Menus []MenuReport
	// Problems are export lines or values that could not be imported.
	Problems []string
}

// MenuReport says what Run did with one menu of the export.
type MenuReport struct {
	Path    string
	Entries int    // module entries written (1 for a singleton)
	Skipped string // why the menu was skipped; empty when imported
}

// ImportsJSON is the OpenTofu configuration (JSON syntax) holding the import blocks.
func (r *Result) ImportsJSON() ([]byte, error) {
	b, err := json.MarshalIndent(map[string]any{"import": r.Imports}, "", " ")
	return append(b, '\n'), err
}

// FetchExport has the router write a terse export to a file, reads it over REST and removes it.
// Sensitive values (passwords, keys) are not exported and therefore never imported.
func FetchExport(ctx context.Context, c *client.Client) (string, error) {
	name := fmt.Sprintf("rosform-import-%d", time.Now().UnixNano())
	file := name + ".rsc"
	if err := c.Command(ctx, "/", "export", map[string]string{"file": name, "terse": ""}, nil); err != nil {
		return "", fmt.Errorf("exporting: %w", err)
	}
	defer func() {
		_ = c.Command(context.WithoutCancel(ctx), "/file", "remove", map[string]string{"numbers": file}, nil)
	}()
	const chunk = 32768
	var b strings.Builder
	for offset := 0; ; offset += chunk {
		var out []struct {
			Data string `json:"data"`
		}
		err := c.Command(ctx, "/file", "read", map[string]string{
			"file": file, "chunk-size": fmt.Sprint(chunk), "offset": fmt.Sprint(offset),
		}, &out)
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", file, err)
		}
		if len(out) == 0 {
			break
		}
		b.WriteString(out[0].Data)
		if len(out[0].Data) < chunk {
			break
		}
	}
	return b.String(), nil
}

// menuInfo is what Run needs of a menu: the schema, the provider's resource and where the module
// puts it.
type menuInfo struct {
	schema   *rosschema.Menu
	resource *provider.Menu
	location []string
	children map[string]bool // names of child menus the module nests under the menu's entries
}

type world struct {
	byPath map[string]*menuInfo
}

func newWorld() (*world, error) {
	var s rosschema.Schema
	if err := json.Unmarshal(embedded.RouterOS725, &s); err != nil {
		return nil, err
	}
	menus, err := provider.Menus()
	if err != nil {
		return nil, err
	}
	w := &world{byPath: map[string]*menuInfo{}}
	for i := range s.Menus {
		w.byPath[s.Menus[i].Path] = &menuInfo{schema: &s.Menus[i], children: map[string]bool{}}
	}
	for i := range menus {
		if mi, ok := w.byPath[menus[i].Path]; ok {
			mi.resource = &menus[i]
		}
	}
	// The module's option tree (module/options.nix): a menu sits under its parent, except where
	// the parent is an ordered list or a singleton with a property of the child's name; then it
	// is the parent's sibling "<parent>/<child>".
	var locate func(p string) []string
	cache := map[string][]string{}
	locate = func(p string) []string {
		if l, ok := cache[p]; ok {
			return l
		}
		parent, ok := w.byPath[path.Dir(p)]
		var l []string
		switch {
		case !ok || path.Dir(p) == "/":
			l = []string{path.Base(p)}
		case hoisted(parent.schema, path.Base(p)):
			pl := locate(parent.schema.Path)
			l = append(slices.Clone(pl[:len(pl)-1]), pl[len(pl)-1]+"/"+path.Base(p))
		default:
			l = append(slices.Clone(locate(parent.schema.Path)), path.Base(p))
		}
		cache[p] = l
		return l
	}
	for p, mi := range w.byPath {
		mi.location = locate(p)
		if parent, ok := w.byPath[path.Dir(p)]; ok && !hoisted(parent.schema, path.Base(p)) {
			parent.children[path.Base(p)] = true
		}
	}
	return w, nil
}

func hoisted(parent *rosschema.Menu, child string) bool {
	if parent.Kind == "list" && parent.Ordered {
		return true
	}
	if parent.Kind != "singleton" {
		return false
	}
	p, ok := parent.Property(child)
	return ok && writable(p)
}

func writable(p *rosschema.Property) bool {
	return !p.ReadOnly && (slices.Contains(p.In, "add") || slices.Contains(p.In, "set"))
}

// entry is one module entry: a singleton's values, an item of a keyed menu, or a rule.
type entry struct {
	item  string            // the RouterOS .id of the item
	key   string            // Nix attribute name (not for singletons and rules)
	find  map[string]string // find, as RouterOS prints the values
	props []arg             // the values, as RouterOS prints them over REST
	unset []string          // the properties that have no value (!name in the export), sorted
	id    string            // the import id of a keyed item: its name
	where []arg             // unkeyed items: values that select the item, for its import id
}

type menuOut struct {
	info    *menuInfo
	entries []entry
}

// Run imports a router: export is its terse export (FetchExport), c reads its items.
func Run(ctx context.Context, c *client.Client, export string) (*Result, error) {
	w, err := newWorld()
	if err != nil {
		return nil, err
	}
	cmds, problems := parseExport(export, func(p string) bool { _, ok := w.byPath[p]; return ok })
	res := &Result{Problems: problems}
	var order []string
	byMenu := map[string][]command{}
	for _, c := range cmds {
		if _, seen := byMenu[c.Path]; !seen {
			order = append(order, c.Path)
		}
		byMenu[c.Path] = append(byMenu[c.Path], c)
	}
	var outs []menuOut
	for _, p := range order {
		mi := w.byPath[p]
		if mi.resource == nil {
			res.Menus = append(res.Menus, MenuReport{Path: p, Skipped: "the provider has no resource for this menu (" + provider.NoResourceReason(mi.schema) + ")"})
			continue
		}
		out, probs, err := importMenu(ctx, c, mi, byMenu[p])
		res.Problems = append(res.Problems, probs...)
		if err != nil {
			res.Menus = append(res.Menus, MenuReport{Path: p, Skipped: err.Error()})
			continue
		}
		res.Menus = append(res.Menus, MenuReport{Path: p, Entries: len(out.entries)})
		outs = append(outs, out)
	}
	sort.SliceStable(outs, func(i, j int) bool { return outs[i].info.schema.Path < outs[j].info.schema.Path })
	res.Nix = writeNix(outs)
	for _, o := range outs {
		res.Imports = append(res.Imports, importsOf(o)...)
	}
	return res, nil
}

// isBuiltIn is the provider's notion of an item RouterOS has by itself.
func isBuiltIn(it client.Item) bool {
	return it["default"] == "true" || it["builtin"] == "true" || it["default-name"] != ""
}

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

func matches(it client.Item, where []arg) bool {
	for _, a := range where {
		v, ok := it[a.Name]
		if !ok || !sameValue(v, a.Value) {
			return false
		}
	}
	return true
}

// props turns the arguments of an export line into the module's values: the properties the
// module can set, with the values RouterOS prints over REST (what the provider compares).
func props(mi *menuInfo, verb string, args []arg, it client.Item, skip ...string) ([]arg, []string) {
	var out []arg
	var probs []string
	for _, a := range args {
		if slices.Contains(skip, a.Name) {
			continue
		}
		p, ok := mi.schema.Property(a.Name)
		if !ok || !writable(p) || !slices.Contains(p.In, verb) {
			probs = append(probs, fmt.Sprintf("%s: %s=%s is not a property %s takes; left out", mi.schema.Path, a.Name, a.Value, verb))
			continue
		}
		v, printed := it[a.Name]
		if !printed {
			v = a.Value
		}
		out = append(out, arg{Name: a.Name, Value: v})
	}
	return out, probs
}

// unsetOf returns the unset properties of an export line that the module can write with verb,
// sorted; the others are problems.
func unsetOf(mi *menuInfo, verb string, cmd command) ([]string, []string) {
	var out, probs []string
	for _, n := range cmd.Unset {
		p, ok := mi.schema.Property(n)
		if !ok || !writable(p) || !slices.Contains(p.In, verb) {
			probs = append(probs, fmt.Sprintf("%s: !%s is not a property %s takes; left out", mi.schema.Path, n, verb))
			continue
		}
		out = append(out, n)
	}
	sort.Strings(out)
	return out, probs
}

// findOf is the find of a set line as RouterOS prints values (yes is true); a bare name selects
// by the menu's key (name, or the key of a fixed menu such as /queue/interface's interface).
func findOf(c command, key string) []arg {
	if c.Find == nil {
		return []arg{{Name: key, Value: c.Name}}
	}
	out := make([]arg, len(c.Find))
	for i, a := range c.Find {
		v := a.Value
		switch v {
		case "yes":
			v = "true"
		case "no":
			v = "false"
		}
		out[i] = arg{Name: a.Name, Value: v}
	}
	return out
}

func toMap(args []arg) map[string]string {
	m := map[string]string{}
	for _, a := range args {
		m[a.Name] = a.Value
	}
	return m
}

func importMenu(ctx context.Context, c *client.Client, mi *menuInfo, cmds []command) (menuOut, []string, error) {
	out := menuOut{info: mi}
	var probs []string
	r := mi.resource
	keyName := r.Key
	if keyName == "" {
		keyName = "name"
	}
	if r.Kind == "singleton" {
		it, err := c.Get(ctx, mi.schema.Path)
		if err != nil {
			return out, nil, err
		}
		var all []arg
		var unset []string
		for _, cmd := range cmds {
			ps, pr := props(mi, "set", cmd.Args, it)
			all = append(all, ps...)
			probs = append(probs, pr...)
			us, pr := unsetOf(mi, "set", cmd)
			unset = append(unset, us...)
			probs = append(probs, pr...)
		}
		sort.Strings(unset)
		out.entries = []entry{{props: all, unset: unset}}
		return out, probs, nil
	}
	items, err := c.List(ctx, mi.schema.Path)
	if err != nil {
		return out, nil, err
	}
	var static, plain []client.Item
	for _, it := range items {
		if it["dynamic"] == "true" && r.Kind != "fixed" {
			continue
		}
		static = append(static, it)
		if !isBuiltIn(it) {
			plain = append(plain, it)
		}
	}
	used := map[string]bool{}
	keys := map[string]bool{}
	// key returns a Nix key for want that is no child menu's name and gives a resource name no
	// other key of the menu gives.
	key := func(want string) string {
		k := want
		for n := 2; mi.children[k] || keys[resourceName(k)]; n++ {
			k = fmt.Sprintf("%s-%d", want, n)
		}
		keys[resourceName(k)] = true
		return k
	}
	// next returns the first unused plain item whose values agree with the line, else the first
	// unused one: export prints items in the order RouterOS lists them.
	next := func(cmd command) client.Item {
		for _, it := range plain {
			if !used[it.ID()] && matches(it, cmd.Args) {
				return it
			}
		}
		for _, it := range plain {
			if !used[it.ID()] {
				return it
			}
		}
		return nil
	}
	for _, cmd := range cmds {
		var it client.Item
		switch {
		case cmd.Verb == "add" && r.Kind == "list":
			name, _ := argValue(cmd.Args, "name")
			for _, x := range static {
				if x["name"] == name && !used[x.ID()] {
					it = x
				}
			}
		case cmd.Verb == "add":
			it = next(cmd)
		case r.Kind == "table" && cmd.Find == nil && isIndex(cmd.Name):
			// set 1 ...: the item at that place in print order (a built-in item of an
			// ordered menu, such as the template of /ip/ipsec/policy).
			if n, _ := strconv.Atoi(cmd.Name); n < len(items) && items[n]["dynamic"] != "true" && !used[items[n].ID()] {
				it = items[n]
			}
		default:
			where := findOf(cmd, keyName)
			for _, x := range static {
				if !used[x.ID()] && matches(x, where) {
					it = x
					break
				}
			}
		}
		if it == nil {
			probs = append(probs, fmt.Sprintf("%s: export line %d matches no item the router lists; left out", mi.schema.Path, cmd.Line))
			continue
		}
		if transient[mi.schema.Path] != "" && it["name"] == transient[mi.schema.Path] {
			probs = append(probs, fmt.Sprintf("%s: %s is RouterOS's own and does not survive a reboot; left out", mi.schema.Path, it["name"]))
			used[it.ID()] = true
			continue
		}
		used[it.ID()] = true
		var e entry
		var pr []string
		switch {
		case r.Kind == "table" && cmd.Verb == "set":
			// A built-in item of an ordered menu: a rule with find.
			if cmd.Find != nil {
				e.find = toMap(findOf(cmd, keyName))
			} else if e.find = builtInFind(it); e.find == nil {
				probs = append(probs, fmt.Sprintf("%s: export line %d sets an item that is not built-in; left out", mi.schema.Path, cmd.Line))
				continue
			}
			e.props, pr = props(mi, "set", cmd.Args, it)
		case r.Kind == "table":
			e.props, pr = props(mi, "add", cmd.Args, it)
		case cmd.Verb == "add" && r.Kind == "list":
			e.props, pr = props(mi, "add", cmd.Args, it)
			e.key = it["name"]
			if mi.children[e.key] || keys[resourceName(e.key)] {
				e.key = key(e.key) // name stays among the props
			} else {
				keys[resourceName(e.key)] = true
				e.props = slices.DeleteFunc(e.props, func(a arg) bool { return a.Name == "name" })
			}
		case cmd.Verb == "add":
			e.props, pr = props(mi, "add", cmd.Args, it)
			e.key = key(label(it, cmd.Args))
		case r.Kind == "fixed" && cmd.Find == nil, r.Kind == "fixed" && len(cmd.Find) == 1 && cmd.Find[0].Name == "default-name" && it["name"] == cmd.Find[0].Value:
			// set ether1, or set [ find default-name=ether1 ] on an item still called so.
			e.props, pr = props(mi, "set", cmd.Args, it, keyName)
			e.key = it[keyName]
			if mi.children[e.key] {
				probs = append(probs, fmt.Sprintf("%s: item %s has the name of a child menu; left out", mi.schema.Path, e.key))
				continue
			}
		default:
			// A built-in item, selected by find (a bare name selects by name).
			e.props, pr = props(mi, "set", cmd.Args, it)
			e.find = toMap(findOf(cmd, keyName))
			want := it["name"]
			switch {
			case want != "":
			case len(cmd.Find) == 1 && sameValue(cmd.Find[0].Value, "true"):
				want = cmd.Find[0].Name // [ find default=yes ]: default
			default:
				want = label(it, cmd.Find)
			}
			e.key = key(want)
		}
		probs = append(probs, pr...)
		e.unset, pr = unsetOf(mi, cmd.Verb, cmd)
		probs = append(probs, pr...)
		if cmd.Verb == "set" && len(e.props) == 0 && len(e.unset) == 0 {
			continue // nothing set: the module has no entry for it
		}
		e.id = it[keyName]
		e.item = it.ID()
		if r.Kind == "unkeyed" && e.find == nil {
			if e.where = whereOf(mi, e.props, it, plain); e.where == nil {
				probs = append(probs, fmt.Sprintf("%s: export line %d: no values select the item alone; left out", mi.schema.Path, cmd.Line))
				continue
			}
		}
		out.entries = append(out.entries, e)
	}
	return out, probs, nil
}

func isIndex(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil && s != "" && s[0] != '-' && s[0] != '+'
}

// builtInFind is the find that selects a built-in item: default=true, builtin=true or its
// default-name. Nil when the item is not built-in.
func builtInFind(it client.Item) map[string]string {
	switch {
	case it["default"] == "true":
		return map[string]string{"default": "true"}
	case it["builtin"] == "true":
		return map[string]string{"builtin": "true"}
	case it["default-name"] != "":
		return map[string]string{"default-name": it["default-name"]}
	}
	return nil
}

// transient are items RouterOS adds by itself, exports as if they were configuration and drops
// again: CHR 7.25 adds /system/keymat-provider default at its first boot and has it no more after
// a reboot. They are not imported (a plan after the reboot would add them back).
var transient = map[string]string{"/system/keymat-provider": "default"}

var nonKey = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// label is the key of an entry without a name: its comment, else its values, as a resource name.
func label(it client.Item, args []arg) string {
	s := it["comment"]
	if s == "" {
		var vals []string
		for _, a := range args {
			if a.Name != "comment" {
				vals = append(vals, a.Value)
			}
		}
		s = strings.Join(vals, "-")
	}
	s = strings.Trim(nonKey.ReplaceAllString(s, "-"), "-")
	if len(s) > 48 {
		s = strings.Trim(s[:48], "-")
	}
	if s == "" {
		s = "item"
	}
	return s
}

// resourceName is the bridge's resource name of a key (module/bridge.nix).
func resourceName(key string) string {
	var b strings.Builder
	for _, c := range []byte(key) {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	s := b.String()
	if letter := s != "" && (s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z' || s[0] == '_'); !letter {
		s = "_" + s
	}
	return s
}

// whereOf returns values that select it alone among items: its configured values, and when other
// items have them too, its other settable values one by one (by name). Nil when nothing does.
func whereOf(mi *menuInfo, configured []arg, it client.Item, items []client.Item) []arg {
	where := slices.Clone(configured)
	unique := func() bool {
		n := 0
		for _, x := range items {
			if matches(x, where) {
				n++
			}
		}
		return n == 1
	}
	if len(where) > 0 && unique() {
		return where
	}
	var names []string
	for _, p := range mi.resource.Props {
		if _, ok := argValue(where, p.Name); ok || !p.Settable || p.Sensitive {
			continue
		}
		if _, ok := it[p.Name]; ok {
			names = append(names, p.Name)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		where = append(where, arg{Name: n, Value: it[n]})
		if unique() {
			return where
		}
	}
	return nil
}

// importsOf returns the import blocks of one menu.
func importsOf(o menuOut) []Import {
	r := o.info.resource
	// withUnset adds the unset properties to a JSON import id.
	withUnset := func(id map[string]any, e entry) string {
		if len(e.unset) > 0 {
			id["unset"] = e.unset
		}
		b, _ := json.Marshal(id)
		return string(b)
	}
	switch r.Kind {
	case "singleton":
		if len(o.entries[0].unset) > 0 {
			return []Import{{To: r.Type + ".this", ID: withUnset(map[string]any{}, o.entries[0])}}
		}
		return []Import{{To: r.Type + ".this", ID: "."}}
	case "table":
		hints := map[string]any{}
		for _, e := range o.entries {
			h := map[string]any{}
			if e.find != nil {
				h["find"] = e.find
			}
			if len(e.unset) > 0 {
				h["unset"] = e.unset
			}
			if len(h) > 0 {
				hints[e.item] = h
			}
		}
		if len(hints) == 0 {
			return []Import{{To: r.Type + ".this", ID: o.info.schema.Path}}
		}
		b, _ := json.Marshal(map[string]any{"path": o.info.schema.Path, "rules": hints})
		return []Import{{To: r.Type + ".this", ID: string(b)}}
	}
	var out []Import
	for _, e := range o.entries {
		var id string
		switch {
		case e.find != nil:
			id = withUnset(map[string]any{"find": e.find}, e)
		case r.Kind == "unkeyed":
			where := map[string]any{}
			for k, v := range toMap(e.where) {
				where[k] = v
			}
			id = withUnset(where, e)
		case len(e.unset) > 0:
			id = withUnset(map[string]any{r.Key: e.id}, e)
		default:
			id = e.id
		}
		out = append(out, Import{To: r.Type + "." + resourceName(e.key), ID: id})
	}
	return out
}
