package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const recordings = "../../internal/schema/testdata/r-dacha-7.25"

func TestBuildMatchesCommittedSchema(t *testing.T) {
	out := filepath.Join(t.TempDir(), "schema.json")
	args := []string{
		"build", "-resource", recordings + "/system-resource.txt", "-o", out,
		recordings + "/interface.txt", recordings + "/ip.txt", recordings + "/other.txt",
	}
	if err := run(context.Background(), args, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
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
	} {
		if err := run(context.Background(), args, &bytes.Buffer{}); err == nil {
			t.Errorf("%q: no error", args)
		}
	}
}
