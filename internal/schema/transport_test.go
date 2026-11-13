package schema

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRouter answers /console/inspect requests from a recording, the way RouterOS does: rows of
// string values, a "self" row first in child answers, completions mixed with hidden rows.
type fakeRouter struct {
	rec      *Recording
	requests int
}

func (f *fakeRouter) inspect(request, path string) ([]map[string]string, error) {
	f.requests++
	switch request {
	case "child":
		if m, ok := f.rec.Menus[path]; ok {
			name := path[strings.LastIndexByte(path, ',')+1:]
			rows := []map[string]string{{"name": name, "node-type": m.NodeType, "type": "self"}}
			for _, c := range m.Children {
				rows = append(rows, map[string]string{"name": c.Name, "node-type": c.NodeType, "type": "child"})
			}
			return rows, nil
		}
		if args, ok := f.rec.Args[path]; ok {
			rows := []map[string]string{{"name": "x", "node-type": "cmd", "type": "self"}}
			for _, a := range args {
				rows = append(rows, map[string]string{"name": a, "node-type": "arg", "type": "child"})
			}
			return rows, nil
		}
	case "syntax":
		rows, _ := f.rec.SyntaxOf(path)
		out := []map[string]string{}
		for _, r := range rows {
			// RouterOS 7.25 sends NUL bytes in the syntax of "routing filter rule add rule";
			// Parse has made them spaces.
			text := strings.Replace(r.Text, "actions  ;", "actions\x00 ;", 1)
			out = append(out, map[string]string{"nested": fmt.Sprint(r.Nested), "nonorm": fmt.Sprint(r.NoNorm), "symbol-type": r.SymbolType, "symbol": r.Symbol, "text": text, "type": "syntax"})
		}
		return out, nil
	case "completion":
		out := []map[string]string{{"completion": "[", "show": "false", "style": "syntax-meta", "type": "completion"}}
		cs := f.rec.CompletionsOf(path)
		if strings.HasSuffix(path, ",get,value-name") {
			cs = f.rec.Values[strings.TrimSuffix(path, ",get,value-name")]
		}
		for _, c := range cs {
			out = append(out, map[string]string{"completion": c.Value, "show": "true", "style": c.Style, "type": "completion"})
		}
		return append(out, map[string]string{"completion": "<value>", "show": "false", "style": "none", "type": "completion"}), nil
	}
	return nil, fmt.Errorf("no such path %q", path)
}

// subset returns the part of the home-router recording below the given roots.
func subset(t *testing.T, roots ...string) *Recording {
	t.Helper()
	full := NewRecording()
	files, _ := filepath.Glob(filepath.Join(recordingDir, "*.txt"))
	for _, f := range files {
		if strings.HasSuffix(f, "system-resource.txt") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := full.Parse(bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
	}
	under := func(p string) bool {
		for _, r := range roots {
			if p == r || strings.HasPrefix(p, r+",") {
				return true
			}
		}
		return false
	}
	sub := NewRecording()
	for p, m := range full.Menus {
		if under(p) {
			sub.Menus[p] = m
			if v, ok := full.Values[p]; ok {
				sub.Values[p] = v
			}
		}
	}
	for c, args := range full.Args {
		if !under(c) {
			continue
		}
		sub.Args[c] = args
		for _, a := range args {
			ap := c + "," + a
			if rows, ok := full.SyntaxOf(ap); ok {
				sub.Syntax[ap] = rows
			}
			if cs := full.CompletionsOf(ap); len(cs) > 0 {
				sub.Completion[ap] = cs
			}
		}
	}
	return sub
}

func schemaJSON(t *testing.T, rec *Recording) string {
	t.Helper()
	var b bytes.Buffer
	if _, err := Build("7.25", rec).WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestRESTRecordsLikeTheRecording walks a fake REST router that answers from the home-router
// recording and checks the result builds to the same schema.
func TestRESTRecordsLikeTheRecording(t *testing.T) {
	want := subset(t, "ip,address", "ip,firewall", "system,identity", "routing,filter")
	router := &fakeRouter{rec: want}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "secret" {
			http.Error(w, `{"error":401}`, http.StatusUnauthorized)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/rest/system/resource/get":
			_ = json.NewEncoder(w).Encode(map[string]string{"ret": "7.25 (stable)"})
		case "/rest/console/inspect":
			rows, err := router.inspect(body["request"], body["path"])
			if err != nil {
				http.Error(w, `{"error":400,"message":"no such command"}`, http.StatusBadRequest)
				return
			}
			if len(rows) == 1 {
				_ = json.NewEncoder(w).Encode(rows[0]) // a single row as a bare object
				return
			}
			_ = json.NewEncoder(w).Encode(rows)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	roots := []string{"ip,address", "ip,firewall", "system,identity", "routing,filter"}
	c := &REST{BaseURL: srv.URL, User: "admin", Password: "secret", Client: srv.Client()}
	v, err := c.Version(context.Background())
	if err != nil || v != "7.25" {
		t.Fatalf("version %q, %v", v, err)
	}
	full, err := c.Record(context.Background(), roots)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := schemaJSON(t, full), schemaJSON(t, want); a != b {
		t.Fatalf("REST recording builds to a different schema (%d vs %d bytes)", len(a), len(b))
	}
	// With SkipSyntax the syntax of rule is not requested, so it is missing from the recording.
	skipping := &REST{BaseURL: srv.URL, User: "admin", Password: "secret", Client: srv.Client(), SkipSyntax: []string{"rule"}}
	got, err := skipping.Record(context.Background(), roots)
	if err != nil {
		t.Fatal(err)
	}
	for ap := range want.Syntax {
		if strings.HasSuffix(ap, ",rule") {
			delete(want.Syntax, ap)
		}
	}
	if a, b := schemaJSON(t, got), schemaJSON(t, want); a != b {
		t.Fatalf("REST recording builds to a different schema (%d vs %d bytes)", len(a), len(b))
	}
	if len(got.Menus) < 10 {
		t.Fatalf("walked only %d menus", len(got.Menus))
	}

	bad := &REST{BaseURL: srv.URL, User: "admin", Password: "wrong", Client: srv.Client()}
	if _, err := bad.Record(context.Background(), []string{"ip,address"}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("wrong password: %v", err)
	}
}

// TestHelperSSH stands in for the ssh client in TestSSHParsesTheScriptOutput.
func TestHelperSSH(t *testing.T) {
	if os.Getenv("ROSFORM_FAKE_SSH") == "" {
		t.Skip("helper process")
	}
	args := os.Args
	command := args[len(args)-1]
	if args[len(args)-2] != "admin@router" {
		fmt.Fprintln(os.Stderr, "unexpected destination", args)
		os.Exit(2)
	}
	var file string
	switch {
	case command == "/system resource print":
		file = "system-resource.txt"
	case strings.HasPrefix(command, ":local rows do={") && strings.Contains(command, `:set ($q->0) "interface"`):
		file = "interface.txt"
	default:
		fmt.Fprintln(os.Stderr, "unexpected command", command)
		os.Exit(2)
	}
	b, err := os.ReadFile(filepath.Join(recordingDir, file))
	if err != nil {
		os.Exit(3)
	}
	// RouterOS ends lines with CRLF over SSH.
	_, _ = os.Stdout.Write(bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n")))
	os.Exit(0)
}

// TestSSHParsesTheScriptOutput runs SSH against a fake ssh client that prints the recorded
// output of the interface walk.
func TestSSHParsesTheScriptOutput(t *testing.T) {
	t.Setenv("ROSFORM_FAKE_SSH", "1")
	s := &SSH{Destination: "admin@router", Command: os.Args[0], Options: []string{"-test.run=^TestHelperSSH$", "--"}}
	v, err := s.Version(context.Background())
	if err != nil || v != "7.25" {
		t.Fatalf("version %q, %v", v, err)
	}
	rec, err := s.Record(context.Background(), []string{"interface"})
	if err != nil {
		t.Fatal(err)
	}
	if a, b := schemaJSON(t, rec), schemaJSON(t, subset(t, "interface")); a != b {
		t.Fatal("SSH recording builds to a different schema than the recording")
	}
	if _, err := (&SSH{Destination: "other", Command: os.Args[0], Options: []string{"-test.run=^TestHelperSSH$", "--"}}).Version(context.Background()); err == nil {
		t.Fatal("a failing ssh client is not an error")
	}
}

func TestDecodeRows(t *testing.T) {
	rows, err := decodeRows(json.RawMessage(`{"name":"a","nested":0}`))
	if err != nil || len(rows) != 1 || rows[0]["nested"] != "0" {
		t.Fatalf("bare object: %v %v", rows, err)
	}
	rows, err = decodeRows(json.RawMessage(` [] `))
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty list: %v %v", rows, err)
	}
}
