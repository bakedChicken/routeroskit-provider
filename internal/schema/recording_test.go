package schema

import (
	"bytes"
	"strings"
	"testing"
)

const sample = "N\tip,address\tdir\tadd:cmd\tget:cmd\tremove:cmd\tset:cmd\r\n" +
	"V\tip,address\tnone:actual-interface\tnone:address\tnone:disabled\n" +
	"A\tip,address,add\taddress\tdisabled\trule\n" +
	"S\tip,address,add,address\n" +
	"0\tfalse\tdefinition\tAddress\tA.B.C.D    (IP address)\n" +
	"S\tip,address,add,disabled\n" +
	"0\tfalse\tdefinition\t\t\n" +
	"E\tip,address,add,disabled\targ:no\targ:yes\n" +
	"S\tip,address,add,rule\n" +
	"0\tfalse\tdefinition\t\tif ( actions\x00 ; [block])\n" +
	"1\tfalse\tdefinition\tactions \tfirst line\n" +
	"\n" +
	"second line\n" +
	"\n" +
	"A\tip,address,set\taddress\tdisabled\tnumbers\n" +
	"R\tip,address,set,address\tip,address,add,address\n" +
	"R\tip,address,set,disabled\tip,address,add,disabled\n" +
	"F\tip,address,set,disabled\tip,address,add,disabled\n" +
	"R\tip,address,set,numbers\tip,address,add,disabled\n"

func TestParse(t *testing.T) {
	rec := NewRecording()
	if err := rec.Parse(strings.NewReader(sample)); err != nil {
		t.Fatal(err)
	}
	m := rec.Menus["ip,address"]
	if m == nil || m.NodeType != "dir" || len(m.Children) != 4 || m.Children[3] != (Child{"set", "cmd"}) {
		t.Fatalf("menu: %+v", m)
	}
	if got := rec.Values["ip,address"]; len(got) != 3 || got[0] != (Completion{"none", "actual-interface"}) {
		t.Fatalf("values: %+v", got)
	}
	rows, ok := rec.SyntaxOf("ip,address,set,address")
	if !ok || len(rows) != 1 || rows[0].Symbol != "Address" || rows[0].Text != "A.B.C.D    (IP address)" {
		t.Fatalf("syntax through R: %+v", rows)
	}
	rule := rec.Syntax["ip,address,add,rule"]
	if len(rule) != 2 {
		t.Fatalf("rule rows: %+v", rule)
	}
	if rule[0].Text != "if ( actions  ; [block])" {
		t.Errorf("NUL not replaced: %q", rule[0].Text)
	}
	if rule[1].Text != "first line\n\nsecond line" {
		t.Errorf("continuation: %q", rule[1].Text)
	}
	if got := rec.CompletionsOf("ip,address,set,disabled"); len(got) != 2 || got[1].Value != "yes" {
		t.Errorf("completions through F: %+v", got)
	}
}

func TestParseErrors(t *testing.T) {
	for name, in := range map[string]string{
		"unknown tag":      "X\tip\n",
		"dangling R":       "R\tip,a,set,x\tip,a,add,x\n",
		"dangling F":       "F\tip,a,set,x\tip,a,add,x\n",
		"text before rows": "S\tip,a,add,x\nloose text\n",
		"child no type":    "N\tip\tpath\taddress\n",
	} {
		if err := NewRecording().Parse(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestWriteToRoundTrips checks that the text form written by WriteTo parses to the same
// recording.
func TestWriteToRoundTrips(t *testing.T) {
	rec := NewRecording()
	if err := rec.Parse(strings.NewReader(sample)); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if _, err := rec.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	again := NewRecording()
	if err := again.Parse(bytes.NewReader(b.Bytes())); err != nil {
		t.Fatal(err)
	}
	var b2 bytes.Buffer
	if _, err := again.WriteTo(&b2); err != nil {
		t.Fatal(err)
	}
	if b.String() != b2.String() {
		t.Fatalf("round trip differs:\n%s\n---\n%s", b.String(), b2.String())
	}
}

func TestParseResourceVersion(t *testing.T) {
	for in, want := range map[string]string{
		"   uptime: 1d\n                  version: 7.25               \n": "7.25",
		"version: 7.20.1 (stable)\n":                                      "7.20.1",
	} {
		got, err := ParseResourceVersion(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseResourceVersion("nothing"); err == nil {
		t.Error("no error without a version line")
	}
}

func TestScript(t *testing.T) {
	s := Script([]string{"ip,address", "system"}, true)
	if strings.Contains(s, "\n") {
		t.Error("script spans lines; SSH and hq exec need one line")
	}
	for _, want := range []string{
		`:set ($q->0) "ip,address"; :set ($q->1) "system";`,
		`:local deep true;`,
		`/console/inspect as-value request=$req path=$p`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	// Only read-only requests: the script must not touch configuration.
	for _, bad := range []string{" add ", " remove", "/system", "/ip "} {
		if strings.Contains(s, bad) {
			t.Errorf("script contains %q", bad)
		}
	}
	if !strings.Contains(Script([]string{""}, false), ":local deep false;") {
		t.Error("shallow script walks")
	}
	m := MeasureScript([]string{""}, true)
	if strings.Contains(m, `:put ("N`) || !strings.Contains(m, ":put ($k.") {
		t.Error("measure script still prints the recording")
	}
}

// TestWriteToReferencesRepeats checks that a syntax or completion list written before is
// written as an R or F reference, as the script does.
func TestWriteToReferencesRepeats(t *testing.T) {
	rec := NewRecording()
	rec.Args["a,add"] = []string{"x", "y"}
	rows := []SyntaxRow{{SymbolType: "definition", Text: "string value"}}
	rec.Syntax["a,add,x"], rec.Syntax["a,add,y"] = rows, rows
	cs := []Completion{{"arg", "no"}, {"arg", "yes"}}
	rec.Completion["a,add,x"], rec.Completion["a,add,y"] = cs, cs
	var b bytes.Buffer
	if _, err := rec.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"R\ta,add,y\ta,add,x\n", "F\ta,add,y\ta,add,x\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in\n%s", want, b.String())
		}
	}
}
