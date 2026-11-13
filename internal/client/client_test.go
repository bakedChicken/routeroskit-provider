package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type recorded struct {
	method, path, body, user, password string
}

func newServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) (*Client, *[]recorded) {
	t.Helper()
	var reqs []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		u, p, _ := r.BasicAuth()
		reqs = append(reqs, recorded{r.Method, r.URL.EscapedPath(), string(b), u, p})
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{URL: srv.URL, Username: "u", Password: "p", RetryWait: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c, &reqs
}

func TestVerbsAndPaths(t *testing.T) {
	c, reqs := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path == "/rest/system/identity" {
				_, _ = io.WriteString(w, `{"name":"r1"}`)
				return
			}
			_, _ = io.WriteString(w, `[{".id":"*1","address":"10.0.0.1/24","disabled":"false"},{".id":"*2","n":5}]`)
		case http.MethodPut:
			_, _ = io.WriteString(w, `{".id":"*3","address":"10.0.0.3/24"}`)
		default:
			_, _ = io.WriteString(w, `[]`)
		}
	})
	ctx := context.Background()

	items, err := c.List(ctx, "/ip/address")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID() != "*1" || items[0]["address"] != "10.0.0.1/24" || items[1]["n"] != "5" {
		t.Fatalf("List = %v", items)
	}
	id, err := c.Get(ctx, "/system/identity")
	if err != nil || id["name"] != "r1" {
		t.Fatalf("Get = %v, %v", id, err)
	}
	added, err := c.Add(ctx, "/ip/address", map[string]string{"address": "10.0.0.3/24"})
	if err != nil || added.ID() != "*3" {
		t.Fatalf("Add = %v, %v", added, err)
	}
	if err := c.Set(ctx, "/ip/address", "*3", map[string]string{"comment": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSingleton(ctx, "/system/identity", map[string]string{"name": "r2"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Move(ctx, "/ip/firewall/filter", "*3", "*1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(ctx, "/ip/address", "*3"); err != nil {
		t.Fatal(err)
	}

	want := []recorded{
		{"GET", "/rest/ip/address", "", "u", "p"},
		{"GET", "/rest/system/identity", "", "u", "p"},
		{"PUT", "/rest/ip/address", `{"address":"10.0.0.3/24"}`, "u", "p"},
		{"PATCH", "/rest/ip/address/%2A3", `{"comment":"x"}`, "u", "p"},
		{"POST", "/rest/system/identity/set", `{"name":"r2"}`, "u", "p"},
		{"POST", "/rest/ip/firewall/filter/move", `{"destination":"*1","numbers":"*3"}`, "u", "p"},
		{"DELETE", "/rest/ip/address/%2A3", "", "u", "p"},
	}
	if len(*reqs) != len(want) {
		t.Fatalf("requests = %v", *reqs)
	}
	for i, w := range want {
		got := (*reqs)[i]
		// url.PathEscape leaves * alone; accept either spelling.
		got.path = strings.ReplaceAll(got.path, "*", "%2A")
		if got != w {
			t.Errorf("request %d = %+v, want %+v", i, got, w)
		}
	}
}

func TestErrorMapping(t *testing.T) {
	c, _ := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/ip/address/*9":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":404,"message":"Not Found"}`)
		case "/rest/auth":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":401,"message":"Unauthorized"}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":400,"message":"Bad Request","detail":"failure: already have such address"}`)
		}
	})
	ctx := context.Background()
	_, err := c.GetItem(ctx, "/ip/address", "*9")
	if !IsNotFound(err) {
		t.Fatalf("GetItem err = %v, want not found", err)
	}
	_, err = c.Get(ctx, "/auth")
	if !IsUnauthorized(err) {
		t.Fatalf("err = %v, want unauthorized", err)
	}
	_, err = c.Add(ctx, "/ip/address", map[string]string{"address": "x"})
	var e *Error
	if !asError(err, &e) || e.Status != 400 || e.Detail != "failure: already have such address" || IsNotFound(err) {
		t.Fatalf("Add err = %#v", err)
	}
	if !strings.Contains(err.Error(), "already have such address") {
		t.Fatalf("message %q lacks detail", err.Error())
	}
}

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}

func TestRetriesOnlyReads(t *testing.T) {
	var gets, puts atomic.Int32
	c, _ := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if gets.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `[]`)
			return
		}
		puts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx := context.Background()
	if _, err := c.List(ctx, "/ip/address"); err != nil {
		t.Fatalf("List after two 503s: %v", err)
	}
	if gets.Load() != 3 {
		t.Fatalf("GETs = %d, want 3", gets.Load())
	}
	if _, err := c.Add(ctx, "/ip/address", nil); err == nil {
		t.Fatal("Add succeeded on 500")
	}
	if puts.Load() != 1 {
		t.Fatalf("PUTs = %d, want 1 (writes are not retried)", puts.Load())
	}
}

func TestNoRetryOn4xx(t *testing.T) {
	var gets atomic.Int32
	c, _ := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})
	if _, err := c.List(context.Background(), "/nope"); !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
	if gets.Load() != 1 {
		t.Fatalf("GETs = %d, want 1", gets.Load())
	}
}

func TestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()
	c, err := New(Config{URL: srv.URL, Timeout: 20 * time.Millisecond, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.Get(context.Background(), "/system/identity"); err == nil {
		t.Fatal("no timeout error")
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("took %v, timeout not applied", time.Since(start))
	}
}

func TestInsecureTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"name":"tls"}`)
	}))
	defer srv.Close()
	strict, _ := New(Config{URL: srv.URL + "/rest/", Retries: -1})
	if _, err := strict.Get(context.Background(), "/system/identity"); err == nil {
		t.Fatal("self-signed certificate accepted without insecure")
	}
	loose, _ := New(Config{URL: srv.URL + "/rest/", Insecure: true})
	got, err := loose.Get(context.Background(), "/system/identity")
	if err != nil || got["name"] != "tls" {
		t.Fatalf("insecure Get = %v, %v", got, err)
	}
}

func TestNewRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "192.0.2.1", "ftp://x", "https://"} {
		if _, err := New(Config{URL: u}); err == nil {
			t.Errorf("New(%q) accepted", u)
		}
	}
}

func TestCommandDecodes(t *testing.T) {
	c, _ := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[{"ret":"ok"}]`)
	})
	var out []map[string]string
	if err := c.Command(context.Background(), "/system/script", "run", nil, &out); err != nil || out[0]["ret"] != "ok" {
		t.Fatalf("Command = %v, %v", out, err)
	}
}
