package schema

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type Recording struct {
	Menus      map[string]*RawMenu
	Args       map[string][]string
	Syntax     map[string][]SyntaxRow
	SyntaxRef  map[string]string
	Values     map[string][]Completion
	Completion map[string][]Completion
	CompRef    map[string]string
}

type RawMenu struct {
	NodeType string
	Children []Child
}

type Child struct {
	Name, NodeType string
}

type SyntaxRow struct {
	Nested     int
	NoNorm     bool
	SymbolType string
	Symbol     string
	Text       string
}

type Completion struct {
	Style, Value string
}

func NewRecording() *Recording {
	return &Recording{
		Menus:      map[string]*RawMenu{},
		Args:       map[string][]string{},
		Syntax:     map[string][]SyntaxRow{},
		SyntaxRef:  map[string]string{},
		Values:     map[string][]Completion{},
		Completion: map[string][]Completion{},
		CompRef:    map[string]string{},
	}
}

func (r *Recording) SyntaxOf(argPath string) ([]SyntaxRow, bool) {
	for range 8 {
		if rows, ok := r.Syntax[argPath]; ok {
			return rows, true
		}
		ref, ok := r.SyntaxRef[argPath]
		if !ok {
			return nil, false
		}
		argPath = ref
	}
	return nil, false
}

var rowStart = regexp.MustCompile(`^\d+\t(true|false)\t`)

func (r *Recording) Parse(in io.Reader) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	var syntaxPath string
	blanks := 0
	n := 0
	for sc.Scan() {
		n++

		line := strings.ReplaceAll(strings.TrimRight(sc.Text(), "\r"), "\x00", " ")
		if syntaxPath != "" {
			if rowStart.MatchString(line) {
				row, err := parseRow(line)
				if err != nil {
					return fmt.Errorf("line %d: %w", n, err)
				}
				r.Syntax[syntaxPath] = append(r.Syntax[syntaxPath], row)
				blanks = 0
				continue
			}
			if strings.TrimSpace(line) == "" {
				blanks++
				continue
			}
			if !isTagged(line) {
				rows := r.Syntax[syntaxPath]
				if len(rows) == 0 {
					return fmt.Errorf("line %d: text before the first syntax row of %s", n, syntaxPath)
				}
				rows[len(rows)-1].Text += strings.Repeat("\n", blanks+1) + line
				blanks = 0
				continue
			}
			syntaxPath = ""
			blanks = 0
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 2 {
			return fmt.Errorf("line %d: no path: %q", n, line)
		}
		path := f[1]
		switch f[0] {
		case "N":
			if len(f) < 3 {
				return fmt.Errorf("line %d: menu without node type", n)
			}
			m := &RawMenu{NodeType: f[2]}
			for _, c := range f[3:] {
				i := strings.LastIndexByte(c, ':')
				if i < 0 {
					return fmt.Errorf("line %d: child without node type: %q", n, c)
				}
				m.Children = append(m.Children, Child{Name: c[:i], NodeType: c[i+1:]})
			}
			r.Menus[path] = m
		case "V":
			cs, err := parseCompletions(f[2:])
			if err != nil {
				return fmt.Errorf("line %d: %w", n, err)
			}
			r.Values[path] = cs
		case "A":
			r.Args[path] = append([]string{}, f[2:]...)
		case "S":
			if len(f) != 2 {
				return fmt.Errorf("line %d: S line with extra fields", n)
			}
			r.Syntax[path] = []SyntaxRow{}
			syntaxPath = path
		case "R":
			if len(f) != 3 {
				return fmt.Errorf("line %d: R line needs a reference", n)
			}
			r.SyntaxRef[path] = f[2]
		case "F":
			if len(f) != 3 {
				return fmt.Errorf("line %d: F line needs a reference", n)
			}
			r.CompRef[path] = f[2]
		case "E":
			cs, err := parseCompletions(f[2:])
			if err != nil {
				return fmt.Errorf("line %d: %w", n, err)
			}
			r.Completion[path] = cs
		default:
			return fmt.Errorf("line %d: unknown tag %q", n, f[0])
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	for from, to := range r.SyntaxRef {
		if _, ok := r.SyntaxOf(to); !ok {
			return fmt.Errorf("syntax of %s refers to %s, which is not recorded", from, to)
		}
	}
	for from, to := range r.CompRef {
		if _, ok := r.Completion[to]; !ok {
			return fmt.Errorf("completions of %s refer to %s, which are not recorded", from, to)
		}
	}
	return nil
}

func (r *Recording) CompletionsOf(argPath string) []Completion {
	if ref, ok := r.CompRef[argPath]; ok {
		return r.Completion[ref]
	}
	return r.Completion[argPath]
}

func isTagged(line string) bool {
	if len(line) < 2 || line[1] != '\t' {
		return false
	}
	return strings.ContainsRune("NVASREF", rune(line[0]))
}

func parseRow(line string) (SyntaxRow, error) {
	f := strings.SplitN(line, "\t", 5)
	if len(f) != 5 {
		return SyntaxRow{}, fmt.Errorf("syntax row needs 5 fields: %q", line)
	}
	nested, err := strconv.Atoi(f[0])
	if err != nil {
		return SyntaxRow{}, err
	}
	return SyntaxRow{Nested: nested, NoNorm: f[1] == "true", SymbolType: f[2], Symbol: f[3], Text: f[4]}, nil
}

func parseCompletions(fields []string) ([]Completion, error) {
	cs := make([]Completion, 0, len(fields))
	for _, c := range fields {
		i := strings.IndexByte(c, ':')
		if i < 0 {
			return nil, fmt.Errorf("completion without style: %q", c)
		}
		cs = append(cs, Completion{Style: c[:i], Value: c[i+1:]})
	}
	return cs, nil
}

func (r *Recording) WriteTo(w io.Writer) (int64, error) {
	var b bytes.Buffer
	for _, p := range sortedKeys(r.Menus) {
		m := r.Menus[p]
		b.WriteString("N\t" + p + "\t" + m.NodeType)
		for _, c := range m.Children {
			b.WriteString("\t" + c.Name + ":" + c.NodeType)
		}
		b.WriteByte('\n')
		if v, ok := r.Values[p]; ok {
			b.WriteString("V\t" + p + completionFields(v) + "\n")
		}
	}

	syntaxSeen, compSeen := map[string]string{}, map[string]string{}
	for _, c := range sortedKeys(r.Args) {
		b.WriteString("A\t" + c)
		for _, a := range r.Args[c] {
			b.WriteString("\t" + a)
		}
		b.WriteByte('\n')
		for _, a := range r.Args[c] {
			ap := c + "," + a
			if rows, ok := r.SyntaxOf(ap); ok {
				var s strings.Builder
				for _, row := range rows {
					fmt.Fprintf(&s, "%d\t%t\t%s\t%s\t%s\n", row.Nested, row.NoNorm, row.SymbolType, row.Symbol, row.Text)
				}
				if ref, ok := syntaxSeen[s.String()]; ok {
					b.WriteString("R\t" + ap + "\t" + ref + "\n")
				} else {
					syntaxSeen[s.String()] = ap
					b.WriteString("S\t" + ap + "\n" + s.String())
				}
			}
			if cs := r.CompletionsOf(ap); len(cs) > 0 {
				f := completionFields(cs)
				if ref, ok := compSeen[f]; ok {
					b.WriteString("F\t" + ap + "\t" + ref + "\n")
				} else {
					compSeen[f] = ap
					b.WriteString("E\t" + ap + f + "\n")
				}
			}
		}
	}
	return b.WriteTo(w)
}

func completionFields(cs []Completion) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString("\t" + c.Style + ":" + c.Value)
	}
	return b.String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var resourceVersion = regexp.MustCompile(`(?m)^\s*version:\s*(\S+)`)

func ParseResourceVersion(out string) (string, error) {
	m := resourceVersion.FindStringSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("no version line in /system resource print output")
	}
	return m[1], nil
}
