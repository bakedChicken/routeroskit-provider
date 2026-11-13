// Package client is the RouterOS REST client the provider uses to talk to a router.
//
// RouterOS 7 serves its configuration tree under /rest: a menu path such as /ip/address maps to
// /rest/ip/address. The verbs follow RouterOS's REST API:
//
//	GET    /rest/<menu>          print: every item of a list menu, or the values of a singleton
//	GET    /rest/<menu>/<id>     one item by its .id
//	PUT    /rest/<menu>          add: creates an item and returns it
//	PATCH  /rest/<menu>/<id>     set on one item
//	DELETE /rest/<menu>/<id>     remove one item
//	POST   /rest/<menu>/<cmd>    any console command (set on a singleton, move, unset, ...)
//
// Every value RouterOS returns is a string; Item keeps them that way. Only GET is retried: the
// other verbs change the router and are not idempotent in general (PUT adds a new item each time).
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Item is one RouterOS item or a singleton's values: property name to value, as RouterOS prints it.
// Items of list menus carry their internal id under ".id".
type Item map[string]string

// ID returns the item's internal id, such as "*1F".
func (i Item) ID() string { return i[".id"] }

// Config configures a Client.
type Config struct {
	// URL is the router's base URL, such as https://192.0.2.1; a trailing /rest is accepted.
	URL      string
	Username string
	Password string
	// Insecure skips TLS certificate verification (self-signed router certificates).
	Insecure bool
	// Timeout bounds each HTTP request; zero means 30 seconds.
	Timeout time.Duration
	// Retries is how many times a failed GET is retried on a transport error or a 5xx answer;
	// zero means 2, a negative value means none.
	Retries int
	// RetryWait is the pause before the first retry, doubled each time; zero means 500ms.
	RetryWait time.Duration
	// HTTPClient replaces the client built from Insecure and Timeout (tests).
	HTTPClient *http.Client
}

// Client talks to one router.
type Client struct {
	base      string
	user      string
	password  string
	http      *http.Client
	retries   int
	retryWait time.Duration
}

// New returns a Client for cfg.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("router url %q: %w", cfg.URL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("router url %q: scheme must be http or https", cfg.URL)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("router url %q: no host", cfg.URL)
	}
	base := strings.TrimSuffix(strings.TrimRight(cfg.URL, "/"), "/rest")
	c := &Client{
		base:      base + "/rest",
		user:      cfg.Username,
		password:  cfg.Password,
		http:      cfg.HTTPClient,
		retries:   cfg.Retries,
		retryWait: cfg.RetryWait,
	}
	if c.retries == 0 {
		c.retries = 2
	}
	if c.retries < 0 {
		c.retries = 0
	}
	if c.retryWait == 0 {
		c.retryWait = 500 * time.Millisecond
	}
	if c.http == nil {
		timeout := cfg.Timeout
		if timeout == 0 {
			timeout = 30 * time.Second
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		if cfg.Insecure {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // opt-in for self-signed routers
		}
		c.http = &http.Client{Timeout: timeout, Transport: tr}
	}
	return c, nil
}

// Error is an error answer from RouterOS, such as
// {"error": 404, "message": "Not Found", "detail": "no such item"}.
type Error struct {
	Method, Path string
	Status       int    // HTTP status
	Message      string // RouterOS "message"
	Detail       string // RouterOS "detail"
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("%s %s: %d", e.Method, e.Path, e.Status)
	if e.Message != "" {
		msg += " " + e.Message
	}
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

// IsNotFound reports whether err is a RouterOS "not found" answer (unknown item or menu).
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// IsUnauthorized reports whether err is a rejected login.
func IsUnauthorized(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusUnauthorized
}

// menuURL turns /ip/address (or ip/address) and further segments into a request URL.
func (c *Client) menuURL(menu string, segments ...string) string {
	var b strings.Builder
	b.WriteString(c.base)
	for _, s := range strings.Split(strings.Trim(menu, "/"), "/") {
		if s == "" {
			continue
		}
		b.WriteByte('/')
		b.WriteString(pathEscape(s))
	}
	for _, s := range segments {
		b.WriteByte('/')
		b.WriteString(pathEscape(s))
	}
	return b.String()
}

// pathEscape escapes a path segment but keeps "*": RouterOS does not decode %2A, so the id *1F
// must be sent as is (DELETE /rest/ip/address/%2A1F answers "missing or invalid resource identifier").
func pathEscape(s string) string {
	return strings.ReplaceAll(url.PathEscape(s), "%2A", "*")
}

func (c *Client) do(ctx context.Context, method, target string, body, out any) error {
	attempts := 1
	if method == http.MethodGet {
		attempts += c.retries
	}
	wait := c.retryWait
	var err error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
			wait *= 2
		}
		var retry bool
		retry, err = c.once(ctx, method, target, body, out)
		if err == nil || !retry {
			return err
		}
	}
	return err
}

// once makes one request; retry reports whether the failure is worth retrying.
func (c *Client) once(ctx context.Context, method, target string, body, out any) (retry bool, err error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return false, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return false, err
	}
	req.SetBasicAuth(c.user, c.password)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return ctx.Err() == nil, fmt.Errorf("%s %s: %w", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return true, fmt.Errorf("%s %s: reading answer: %w", method, target, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := &Error{Method: method, Path: strings.TrimPrefix(target, c.base), Status: resp.StatusCode}
		var ans struct {
			Message string `json:"message"`
			Detail  string `json:"detail"`
		}
		if json.Unmarshal(data, &ans) == nil {
			e.Message, e.Detail = ans.Message, ans.Detail
		} else {
			e.Message = strings.TrimSpace(string(data))
		}
		return resp.StatusCode >= 500, e
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return false, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return false, fmt.Errorf("%s %s: decoding answer: %w", method, target, err)
	}
	return false, nil
}

// List returns every item of a list menu, in the router's order.
func (c *Client) List(ctx context.Context, menu string) ([]Item, error) {
	var raw []map[string]any
	if err := c.do(ctx, http.MethodGet, c.menuURL(menu), nil, &raw); err != nil {
		return nil, err
	}
	items := make([]Item, len(raw))
	for i, r := range raw {
		items[i] = stringify(r)
	}
	return items, nil
}

// Get returns the values of a singleton menu, such as /system/identity.
func (c *Client) Get(ctx context.Context, menu string) (Item, error) {
	var raw map[string]any
	if err := c.do(ctx, http.MethodGet, c.menuURL(menu), nil, &raw); err != nil {
		return nil, err
	}
	return stringify(raw), nil
}

// GetItem returns one item of a list menu by its .id.
func (c *Client) GetItem(ctx context.Context, menu, id string) (Item, error) {
	var raw map[string]any
	if err := c.do(ctx, http.MethodGet, c.menuURL(menu, id), nil, &raw); err != nil {
		return nil, err
	}
	return stringify(raw), nil
}

// Add adds an item to a list menu and returns it as RouterOS stored it.
func (c *Client) Add(ctx context.Context, menu string, values map[string]string) (Item, error) {
	var raw map[string]any
	if err := c.do(ctx, http.MethodPut, c.menuURL(menu), values, &raw); err != nil {
		return nil, err
	}
	return stringify(raw), nil
}

// Set sets values on one item of a list menu.
func (c *Client) Set(ctx context.Context, menu, id string, values map[string]string) error {
	return c.do(ctx, http.MethodPatch, c.menuURL(menu, id), values, nil)
}

// SetSingleton sets values of a singleton menu.
func (c *Client) SetSingleton(ctx context.Context, menu string, values map[string]string) error {
	return c.do(ctx, http.MethodPost, c.menuURL(menu, "set"), values, nil)
}

// Remove removes one item of a list menu.
func (c *Client) Remove(ctx context.Context, menu, id string) error {
	return c.do(ctx, http.MethodDelete, c.menuURL(menu, id), nil, nil)
}

// Move moves the item id in front of the item before (RouterOS "move numbers=id destination=before").
func (c *Client) Move(ctx context.Context, menu, id, before string) error {
	return c.Command(ctx, menu, "move", map[string]string{"numbers": id, "destination": before}, nil)
}

// Command runs a console command of a menu, such as "move" or "unset", with POST.
func (c *Client) Command(ctx context.Context, menu, command string, args map[string]string, out any) error {
	if args == nil {
		args = map[string]string{}
	}
	return c.do(ctx, http.MethodPost, c.menuURL(menu, command), args, out)
}

// stringify turns a decoded JSON object into an Item; RouterOS sends strings, anything else is
// formatted as JSON.
func stringify(raw map[string]any) Item {
	it := make(Item, len(raw))
	for k, v := range raw {
		switch v := v.(type) {
		case string:
			it[k] = v
		case nil:
			it[k] = ""
		default:
			b, _ := json.Marshal(v)
			it[k] = string(b)
		}
	}
	return it
}
