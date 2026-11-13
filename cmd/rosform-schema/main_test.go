package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	recordings   = "../../internal/schema/testdata/home-router-7.25"
	chrRecording = "../../internal/schema/testdata/chr-7.25/recording.txt"
)

// TestBuildMatchesCommittedSchema runs the commands schema/README.org gives to rebuild the
// committed schema.
func TestBuildMatchesCommittedSchema(t *testing.T) {
	dir := t.TempDir()
	chr, homeRouter, out := filepath.Join(dir, "chr.json"), filepath.Join(dir, "home-router.json"), filepath.Join(dir, "schema.json")
	for _, args := range [][]string{
		{"build", "-source", "chr", "-version", "7.25", "-o", chr, chrRecording},
		{
			"build", "-source", "home-router", "-resource", recordings + "/system-resource.txt", "-o", homeRouter,
			recordings + "/interface.txt", recordings + "/ip.txt", recordings + "/other.txt",
		},
		{"merge", "-o", out, chr, homeRouter},
	} {
		if err := run(context.Background(), args, &bytes.Buffer{}); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../schema/routeros-7.25.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("build output differs from schema/routeros-7.25.json")
	}
}

func TestScriptCommand(t *testing.T) {
	var b bytes.Buffer
	if err := run(context.Background(), []string{"script", "ip,address"}, &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `:set ($q->0) "ip,address"`) {
		t.Fatalf("script: %s", b.String())
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"nope"},
		{"build"},
		{"build", "-version", "7.25"},
		{"record", "-transport", "rest"},
		{"record", "-transport", "ssh"},
		{"record", "-transport", "telnet"},
		{"merge", "a.json"},
		{"diff", "a.json"},
	} {
		if err := run(context.Background(), args, &bytes.Buffer{}); err == nil {
			t.Errorf("%q: no error", args)
		}
	}
}

func TestMergeAndDiff(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	base := write("chr.json", `{"format":1,"routeros":"7.25","menus":[
		{"path":"/interface","nodeType":"path","source":"chr","kind":"none","menus":["bridge"]},
		{"path":"/interface/bridge","nodeType":"dir","source":"chr","kind":"list"}]}`)
	ref := write("home-router.json", `{"format":1,"routeros":"7.25","menus":[
		{"path":"/interface","nodeType":"path","source":"home-router","kind":"none","menus":["bridge","lte"]},
		{"path":"/interface/bridge","nodeType":"dir","source":"home-router","kind":"list"},
		{"path":"/interface/lte","nodeType":"dir","source":"home-router","kind":"fixed"}]}`)
	merged := filepath.Join(dir, "merged.json")
	if err := run(context.Background(), []string{"merge", "-o", merged, base, ref}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(merged)
	if !strings.Contains(string(b), `"path": "/interface/lte"`) || !strings.Contains(string(b), `"source": "home-router"`) {
		t.Fatalf("merged: %s", b)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"diff", base, ref}, &out); err == nil {
		t.Fatalf("diff without -merged passes:\n%s", out.String())
	}
	out.Reset()
	if err := run(context.Background(), []string{"diff", "-merged", merged, base, ref}, &out); err != nil {
		t.Fatalf("diff with -merged: %v\n%s", err, out.String())
	}
	if out.String() != "~ /interface/lte: menu missing\n" {
		t.Fatalf("diff output %q", out.String())
	}
}
