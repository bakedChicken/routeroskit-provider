package schema

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	recordingDir    = "testdata/home-router-7.25"
	chrRecording    = "testdata/chr-7.25/recording.txt"
	committedSchema = "../../schema/routeros-7.25.json"
)

var (
	recordedOnce   sync.Once
	recordedSchema *Schema
	recordedErr    error

	chrOnce   sync.Once
	chrSchema *Schema
	chrErr    error
)

// recorded builds the 7.25 schema from the home-router recordings, once per test binary.
func recorded(t *testing.T) *Schema {
	t.Helper()
	recordedOnce.Do(func() {
		res, err := os.ReadFile(filepath.Join(recordingDir, "system-resource.txt"))
		if err != nil {
			recordedErr = err
			return
		}
		version, err := ParseResourceVersion(string(res))
		if err != nil {
			recordedErr = err
			return
		}
		rec := NewRecording()
		files, _ := filepath.Glob(filepath.Join(recordingDir, "*.txt"))
		for _, f := range files {
			if strings.HasSuffix(f, "system-resource.txt") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				recordedErr = err
				return
			}
			if err := rec.Parse(bytes.NewReader(b)); err != nil {
				recordedErr = err
				return
			}
		}
		recordedSchema = Build(version, rec)
		recordedSchema.SetSource("home-router")
	})
	if recordedErr != nil {
		t.Fatal(recordedErr)
	}
	return recordedSchema
}

// chr builds the 7.25 schema from the recording of a clean CHR, once per test binary.
func chr(t *testing.T) *Schema {
	t.Helper()
	chrOnce.Do(func() {
		b, err := os.ReadFile(chrRecording)
		if err != nil {
			chrErr = err
			return
		}
		rec := NewRecording()
		if chrErr = rec.Parse(bytes.NewReader(b)); chrErr != nil {
			return
		}
		chrSchema = Build("7.25", rec)
		chrSchema.SetSource("chr")
	})
	if chrErr != nil {
		t.Fatal(chrErr)
	}
	return chrSchema
}

// committed is the schema schema/routeros-7.25.json holds: CHR's, with the menus of packages
// CHR does not run taken from home-router.
func committed(t *testing.T) *Schema {
	t.Helper()
	return Merge(chr(t), recorded(t))
}

// TestCommittedSchemaIsReproducible checks that schema/routeros-7.25.json is what the recordings
// build to.
func TestCommittedSchemaIsReproducible(t *testing.T) {
	s := committed(t)
	var b bytes.Buffer
	if _, err := s.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(committedSchema)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.Bytes(), got) {
		t.Fatal("schema/routeros-7.25.json differs from the schema built from " + chrRecording + " and " +
			recordingDir + "; rebuild it as schema/README.org says")
	}
	if s.RouterOS != "7.25" {
		t.Fatalf("version %q, want 7.25", s.RouterOS)
	}
}

// TestCommittedSchemaMarksHomeRouterParts checks that everything home-router has and CHR lacks (menus,
// commands and properties of packages and hardware a CHR does not have) is in the committed
// schema, marked as taken from home-router, and that nothing else is so marked. It logs the
// differences.
func TestCommittedSchemaMarksHomeRouterParts(t *testing.T) {
	s := committed(t)
	fromHomeRouter := map[string]bool{}
	for _, d := range Compare(chr(t), recorded(t)) {
		t.Log(d)
		if !d.Missing() {
			continue
		}
		fromHomeRouter[d.Path+" "+d.What+" "+d.Name] = true
		m, ok := s.Menu(d.Path)
		switch {
		case !ok:
			t.Errorf("%s: not in the committed schema", d)
		case d.What == "menu" && m.Source != "home-router",
			d.What == "command" && m.CommandSources[d.Name] != "home-router":
			t.Errorf("%s: not marked as from home-router", d)
		case d.What == "property":
			if p, ok := m.Property(d.Name); !ok || p.Source != "home-router" {
				t.Errorf("%s: not marked as from home-router", d)
			}
		}
	}
	marked := 0
	for _, m := range s.Menus {
		if m.Source != "chr" {
			marked++
			if !fromHomeRouter[m.Path+" menu "] {
				t.Errorf("%s: source %q, but CHR has it", m.Path, m.Source)
			}
			continue
		}
		for c, src := range m.CommandSources {
			marked++
			if src != "home-router" || !fromHomeRouter[m.Path+" command "+c] {
				t.Errorf("%s: command %s source %q", m.Path, c, src)
			}
		}
		for _, p := range m.Properties {
			if p.Source != "" {
				marked++
				if p.Source != "home-router" || !fromHomeRouter[m.Path+" property "+p.Name] {
					t.Errorf("%s: property %s source %q", m.Path, p.Name, p.Source)
				}
			}
		}
	}
	if marked != len(fromHomeRouter) {
		t.Errorf("%d parts marked as from home-router, want %d", marked, len(fromHomeRouter))
	}
	t.Logf("%d menus, commands and properties are taken from home-router", marked)
}

// exportCommand is one command of an export: /path cmd key=value...
type exportCommand struct {
	line int
	path string // /ip/address
	cmd  string
	keys []string
}

// parseExport reads the commands of a RouterOS export: section headers (/ip address) with the
// command on the same line or on the lines that follow.
func parseExport(t *testing.T, path string) []exportCommand {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []exportCommand
	section := ""
	sc := bufio.NewScanner(f)
	n, pending := 0, ""
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if strings.HasSuffix(line, "\\") {
			pending += strings.TrimSuffix(line, "\\")
			continue
		}
		line, pending = pending+line, ""
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		words := tokens(line)
		if strings.HasPrefix(line, "/") {
			var menu []string
			words[0] = strings.TrimPrefix(words[0], "/")
			i := 0
			for ; i < len(words) && !strings.ContainsAny(words[i], "=[\"") && !isCommand(words[i]); i++ {
				menu = append(menu, words[i])
			}
			section = "/" + strings.Join(menu, "/")
			words = words[i:]
			if len(words) == 0 {
				continue
			}
		}
		if section == "" {
			t.Fatalf("%s:%d: command outside a section", path, n)
		}
		c := exportCommand{line: n, path: section, cmd: words[0]}
		prefix := ""
		for _, w := range words[1:] {
			k, _, ok := strings.Cut(w, "=")
			if !ok || strings.HasPrefix(w, "[") {
				continue // an item name or [ find ... ]
			}
			// ".role" continues the dotted prefix of the key before it (local.address .role).
			if strings.HasPrefix(k, ".") {
				k = prefix + k[1:]
			}
			if i := strings.LastIndexByte(k, '.'); i >= 0 {
				prefix = k[:i+1]
			}
			c.keys = append(c.keys, k)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func isCommand(w string) bool {
	switch w {
	case "add", "set", "remove", "unset", "enable", "disable", "move", "print", "export":
		return true
	}
	return false
}

// tokens splits an export line into words, keeping quoted strings and [ ... ] together.
func tokens(line string) []string {
	var out []string
	var b strings.Builder
	quoted, depth := false, 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quoted && c == '\\' && i+1 < len(line):
			b.WriteByte(c)
			i++
			b.WriteByte(line[i])
			continue
		case c == '"':
			quoted = !quoted
		case !quoted && c == '[':
			depth++
		case !quoted && c == ']':
			depth--
		case !quoted && depth == 0 && c == ' ':
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
			continue
		}
		b.WriteByte(c)
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// coverageGaps lists the menus, commands and properties the export commands use that the
// schema lacks.
func coverageGaps(s *Schema, cmds []exportCommand) []string {
	var gaps []string
	for _, c := range cmds {
		m, ok := s.Menu(c.path)
		if !ok {
			gaps = append(gaps, fmt.Sprintf("line %d: menu %s is not in the schema", c.line, c.path))
			continue
		}
		if !contains(m.Commands, c.cmd) {
			gaps = append(gaps, fmt.Sprintf("line %d: %s has no command %s", c.line, c.path, c.cmd))
			continue
		}
		for _, k := range c.keys {
			p, ok := m.Property(k)
			if !ok {
				gaps = append(gaps, fmt.Sprintf("line %d: %s has no property %s", c.line, c.path, k))
				continue
			}
			if !contains(p.In, c.cmd) {
				gaps = append(gaps, fmt.Sprintf("line %d: %s %s does not take %s (it is in %v)", c.line, c.path, c.cmd, k, p.In))
			}
		}
	}
	return gaps
}

// TestSchemaCoversHomeRouter checks that every menu, command and property home-router's export uses is in
// the committed schema.
func TestSchemaCoversHomeRouter(t *testing.T) {
	s := committed(t)
	cmds := parseExport(t, "testdata/home-router.rsc")
	if len(cmds) < 100 {
		t.Fatalf("parsed only %d commands from the export", len(cmds))
	}
	for _, g := range coverageGaps(s, cmds) {
		t.Error(g)
	}
	menus := map[string]bool{}
	for _, c := range cmds {
		menus[c.path] = true
	}
	t.Logf("%d commands over %d menus of home-router are covered", len(cmds), len(menus))
}

func TestCoverageGapsReportsMissing(t *testing.T) {
	s := recorded(t)
	gaps := coverageGaps(s, []exportCommand{
		{line: 1, path: "/ip/nonexistent", cmd: "add"},
		{line: 2, path: "/ip/address", cmd: "frobnicate"},
		{line: 3, path: "/ip/address", cmd: "add", keys: []string{"address", "no-such-property"}},
		{line: 4, path: "/ip/address", cmd: "set", keys: []string{"actual-interface"}},
	})
	if len(gaps) != 4 {
		t.Fatalf("got %d gaps, want 4: %q", len(gaps), gaps)
	}
}

func TestParseExport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.rsc")
	src := "# header\n/ip dhcp-client\n# comment\nadd interface=ether5 name=client1\n" +
		"/routing bgp connection add local.address=192.0.2.1 .role=ibgp name=\"a b\" \\\n    output.network=X\n" +
		"/ip service set ftp disabled=yes\n/ipv6 nd set [ find default=yes ] disabled=yes\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := parseExport(t, path)
	want := []exportCommand{
		{path: "/ip/dhcp-client", cmd: "add", keys: []string{"interface", "name"}},
		{path: "/routing/bgp/connection", cmd: "add", keys: []string{"local.address", "local.role", "name", "output.network"}},
		{path: "/ip/service", cmd: "set", keys: []string{"disabled"}},
		{path: "/ipv6/nd", cmd: "set", keys: []string{"disabled"}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d commands, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].path != want[i].path || got[i].cmd != want[i].cmd || strings.Join(got[i].keys, " ") != strings.Join(want[i].keys, " ") {
			t.Errorf("command %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}
