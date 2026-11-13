package schema

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
)

// A Recorder walks a router's command tree with read-only /console/inspect requests.
type Recorder interface {
	// Record walks the tree below each root (inspect paths; "" is the whole tree).
	Record(ctx context.Context, roots []string) (*Recording, error)
	// Version returns the RouterOS version, such as "7.25".
	Version(ctx context.Context) (string, error)
}

// SSH records through the RouterOS CLI: it runs Script over one SSH session with the system ssh
// client and parses the output with Recording.Parse, the same parser the committed recordings
// are built with.
type SSH struct {
	Destination string   // such as admin@192.0.2.1
	Options     []string // extra ssh options, such as "-p", "2222"
	Command     string   // ssh client; default "ssh"
}

func (s *SSH) run(ctx context.Context, command string) ([]byte, error) {
	name := s.Command
	if name == "" {
		name = "ssh"
	}
	args := append(append([]string{}, s.Options...), s.Destination, command)
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ssh %s: %w: %s", s.Destination, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Record implements Recorder.
func (s *SSH) Record(ctx context.Context, roots []string) (*Recording, error) {
	out, err := s.run(ctx, Script(roots, true))
	if err != nil {
		return nil, err
	}
	rec := NewRecording()
	if err := rec.Parse(bytes.NewReader(out)); err != nil {
		return nil, err
	}
	return rec, nil
}

// Version implements Recorder.
func (s *SSH) Version(ctx context.Context) (string, error) {
	out, err := s.run(ctx, "/system resource print")
	if err != nil {
		return "", err
	}
	return ParseResourceVersion(string(out))
}

// REST records through the REST API: POST /rest/console/inspect with {"request", "path"}.
type REST struct {
	BaseURL        string // such as https://192.0.2.1
	User, Password string
	Client         *http.Client
	// SkipSyntax names arguments whose syntax is not requested. tikoci/restraml skips where,
	// do, else, rule, command and on-error because asking crashed the REST server of older
	// versions; RouterOS 7.25 answers all of them (nix/tests/schema.nix asks), so none are
	// skipped by default.
	SkipSyntax []string
}

func (c *REST) post(ctx context.Context, path string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/rest"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(c.User, c.Password)
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST /rest%s %s: %s: %s", path, b, resp.Status, strings.TrimSpace(string(data)))
	}
	return json.Unmarshal(data, out)
}

// inspect runs one /console/inspect request. RouterOS answers with a list of rows whose values
// are all strings; a single row may come back as a bare object.
func (c *REST) inspect(ctx context.Context, request, path string) ([]map[string]string, error) {
	var raw json.RawMessage
	if err := c.post(ctx, "/console/inspect", map[string]string{"request": request, "path": path}, &raw); err != nil {
		return nil, err
	}
	return decodeRows(raw)
}

func decodeRows(raw json.RawMessage) ([]map[string]string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '{' {
		raw = append(append([]byte{'['}, raw...), ']')
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]map[string]string, len(rows))
	for i, r := range rows {
		out[i] = map[string]string{}
		for k, v := range r {
			out[i][k] = fmt.Sprint(v)
		}
	}
	return out, nil
}

// Version implements Recorder.
func (c *REST) Version(ctx context.Context) (string, error) {
	var res map[string]any
	if err := c.post(ctx, "/system/resource/get", map[string]string{"value-name": "version"}, &res); err != nil {
		return "", err
	}
	v, _ := res["ret"].(string)
	if f := strings.Fields(v); len(f) > 0 {
		return f[0], nil
	}
	return "", fmt.Errorf("no version in /system/resource/get answer")
}

// Record implements Recorder. It makes the same requests as Script, one HTTP call each.
func (c *REST) Record(ctx context.Context, roots []string) (*Recording, error) {
	return walk(ctx, c.inspect, roots, c.SkipSyntax)
}

type inspectFunc func(ctx context.Context, request, path string) ([]map[string]string, error)

func join(p, name string) string {
	if p == "" {
		return name
	}
	return p + "," + name
}

// walk mirrors Script on top of single inspect requests.
func walk(ctx context.Context, inspect inspectFunc, roots []string, skipSyntax []string) (*Recording, error) {
	rec := NewRecording()
	queue := append([]string{}, roots...)
	completions := func(path string) ([]Completion, error) {
		rows, err := inspect(ctx, "completion", path)
		if err != nil {
			return nil, err
		}
		var cs []Completion
		for _, r := range rows {
			if r["show"] == "true" && (r["style"] == "none" || r["style"] == "arg") {
				cs = append(cs, Completion{Style: r["style"], Value: r["completion"]})
			}
		}
		return cs, nil
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		rows, err := inspect(ctx, "child", p)
		if err != nil {
			return nil, err
		}
		m := &RawMenu{}
		var cmds []string
		hasGet := false
		for _, r := range rows {
			t, n := r["node-type"], r["name"]
			if r["type"] == "self" {
				m.NodeType = t
				continue
			}
			m.Children = append(m.Children, Child{Name: n, NodeType: t})
			if t == "dir" || t == "path" {
				queue = append(queue, join(p, n))
			}
			if t == "cmd" && p != "" {
				switch n {
				case "add", "set":
					cmds = append(cmds, join(p, n))
				case "get":
					hasGet = true
				}
			}
		}
		rec.Menus[p] = m
		if hasGet {
			cs, err := completions(p + ",get,value-name")
			if err != nil {
				return nil, err
			}
			rec.Values[p] = cs
		}
		for _, c := range cmds {
			rows, err := inspect(ctx, "child", c)
			if err != nil {
				return nil, err
			}
			args := []string{}
			for _, r := range rows {
				if r["type"] == "child" {
					args = append(args, r["name"])
				}
			}
			rec.Args[c] = args
			for _, a := range args {
				ap := c + "," + a
				if !contains(skipSyntax, a) {
					srows, err := inspect(ctx, "syntax", ap)
					if err != nil {
						return nil, err
					}
					syn := make([]SyntaxRow, 0, len(srows))
					for _, s := range srows {
						var nested int
						_, _ = fmt.Sscan(s["nested"], &nested)
						// The NUL bytes of "routing filter rule add rule" become spaces, as in Parse.
						syn = append(syn, SyntaxRow{
							Nested: nested, NoNorm: s["nonorm"] == "true", SymbolType: s["symbol-type"],
							Symbol: strings.ReplaceAll(s["symbol"], "\x00", " "), Text: strings.ReplaceAll(s["text"], "\x00", " "),
						})
					}
					rec.Syntax[ap] = syn
				}
				cs, err := completions(ap)
				if err != nil {
					return nil, err
				}
				if len(cs) > 0 {
					rec.Completion[ap] = cs
				}
			}
		}
	}
	return rec, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
