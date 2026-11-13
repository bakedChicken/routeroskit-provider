package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bakedChicken/rosform/internal/client"
)

// fakeRouter is a small RouterOS REST server: list menus with add, set, unset, remove and move,
// and singleton menus with set and unset. Booleans are stored as RouterOS prints them
// (true/false).
type fakeRouter struct {
	mu         sync.Mutex
	lists      map[string][]client.Item
	singletons map[string]client.Item
	next       int
	// normalise rewrites a value as RouterOS would print it (menu, property, value).
	normalise func(menu, prop, value string) string
	// defaults are values add gives properties it is not given (menu, property, value).
	defaults map[string]map[string]string
	log      []string
}

func newFakeRouter(t *testing.T) (*fakeRouter, *client.Client) {
	t.Helper()
	f := &fakeRouter{lists: map[string][]client.Item{}, singletons: map[string]client.Item{}, next: 1}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := client.New(client.Config{URL: srv.URL, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func (f *fakeRouter) value(menu, prop, v string) string {
	switch v {
	case "yes":
		v = "true"
	case "no":
		v = "false"
	}
	if f.normalise != nil {
		v = f.normalise(menu, prop, v)
	}
	return v
}

func (f *fakeRouter) ids(menu string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, it := range f.lists[menu] {
		out = append(out, it.ID())
	}
	return out
}

func (f *fakeRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	segs := strings.Split(strings.TrimPrefix(r.URL.Path, "/rest"), "/")
	var args map[string]string
	b, _ := io.ReadAll(r.Body)
	if len(b) > 0 {
		if err := json.Unmarshal(b, &args); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	last := segs[len(segs)-1]
	parent := strings.Join(segs[:len(segs)-1], "/")
	f.log = append(f.log, r.Method+" "+r.URL.Path)
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	fail := func(status int, detail string) {
		w.WriteHeader(status)
		reply(map[string]any{"error": status, "message": http.StatusText(status), "detail": detail})
	}
	menu := strings.Join(segs, "/")
	switch {
	case r.Method == http.MethodGet:
		if it, ok := f.singletons[menu]; ok {
			reply(it)
			return
		}
		if items, ok := f.lists[menu]; ok {
			reply(items)
			return
		}
		if i := slices.IndexFunc(f.lists[parent], func(it client.Item) bool { return it.ID() == last }); i >= 0 {
			reply(f.lists[parent][i])
			return
		}
		fail(404, "no such command or directory")
	case r.Method == http.MethodPost && last == "unset":
		if it, ok := f.singletons[parent]; ok {
			delete(it, args["value-name"])
			reply([]any{})
			return
		}
		i := slices.IndexFunc(f.lists[parent], func(it client.Item) bool { return it.ID() == args["numbers"] })
		if i < 0 {
			fail(400, "no such item")
			return
		}
		delete(f.lists[parent][i], args["value-name"])
		reply([]any{})
	case r.Method == http.MethodPost && last == "set":
		it, ok := f.singletons[parent]
		if !ok {
			fail(404, "no such menu")
			return
		}
		for k, v := range args {
			it[k] = f.value(parent, k, v)
		}
		reply([]any{})
	case r.Method == http.MethodPost && last == "move":
		items := f.lists[parent]
		from := slices.IndexFunc(items, func(it client.Item) bool { return it.ID() == args["numbers"] })
		to := slices.IndexFunc(items, func(it client.Item) bool { return it.ID() == args["destination"] })
		if from < 0 || to < 0 {
			fail(400, "no such item")
			return
		}
		it := items[from]
		items = slices.Delete(items, from, from+1)
		if from < to {
			to--
		}
		f.lists[parent] = slices.Insert(items, to, it)
		reply([]any{})
	case r.Method == http.MethodPut:
		if _, ok := f.lists[menu]; !ok {
			fail(404, "no such menu")
			return
		}
		it := client.Item{".id": fmt.Sprintf("*%X", f.next), "dynamic": "false", "disabled": "false"}
		f.next++
		for k, v := range f.defaults[menu] {
			it[k] = v
		}
		for k, v := range args {
			it[k] = f.value(menu, k, v)
		}
		f.lists[menu] = append(f.lists[menu], it)
		reply(it)
	case r.Method == http.MethodPatch || r.Method == http.MethodDelete:
		items := f.lists[parent]
		i := slices.IndexFunc(items, func(it client.Item) bool { return it.ID() == last })
		if i < 0 {
			fail(404, "no such item")
			return
		}
		if r.Method == http.MethodDelete {
			f.lists[parent] = slices.Delete(items, i, i+1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		for k, v := range args {
			items[i][k] = f.value(parent, k, v)
		}
		reply(items[i])
	default:
		fail(400, "unsupported")
	}
}
