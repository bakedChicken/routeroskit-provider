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

type Item map[string]string

func (i Item) ID() string { return i[".id"] }

type Config struct {
	URL      string
	Username string
	Password string

	Insecure bool

	Timeout time.Duration

	Retries int

	RetryWait time.Duration

	HTTPClient *http.Client
}

type Client struct {
	base      string
	user      string
	password  string
	http      *http.Client
	retries   int
	retryWait time.Duration
}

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
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
		}
		c.http = &http.Client{Timeout: timeout, Transport: tr}
	}
	return c, nil
}

type Error struct {
	Method, Path string
	Status       int
	Message      string
	Detail       string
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

func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func IsUnauthorized(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusUnauthorized
}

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

func (c *Client) Get(ctx context.Context, menu string) (Item, error) {
	var raw map[string]any
	if err := c.do(ctx, http.MethodGet, c.menuURL(menu), nil, &raw); err != nil {
		return nil, err
	}
	return stringify(raw), nil
}

func (c *Client) GetItem(ctx context.Context, menu, id string) (Item, error) {
	var raw map[string]any
	if err := c.do(ctx, http.MethodGet, c.menuURL(menu, id), nil, &raw); err != nil {
		return nil, err
	}
	return stringify(raw), nil
}

func (c *Client) Add(ctx context.Context, menu string, values map[string]string) (Item, error) {
	var raw map[string]any
	if err := c.do(ctx, http.MethodPut, c.menuURL(menu), values, &raw); err != nil {
		return nil, err
	}
	return stringify(raw), nil
}

func (c *Client) Set(ctx context.Context, menu, id string, values map[string]string) error {
	return c.do(ctx, http.MethodPatch, c.menuURL(menu, id), values, nil)
}

func (c *Client) SetSingleton(ctx context.Context, menu string, values map[string]string) error {
	return c.do(ctx, http.MethodPost, c.menuURL(menu, "set"), values, nil)
}

func (c *Client) Remove(ctx context.Context, menu, id string) error {
	return c.do(ctx, http.MethodDelete, c.menuURL(menu, id), nil, nil)
}

func (c *Client) Move(ctx context.Context, menu, id, before string) error {
	return c.Command(ctx, menu, "move", map[string]string{"numbers": id, "destination": before}, nil)
}

func (c *Client) Command(ctx context.Context, menu, command string, args map[string]string, out any) error {
	if args == nil {
		args = map[string]string{}
	}
	return c.do(ctx, http.MethodPost, c.menuURL(menu, command), args, out)
}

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
