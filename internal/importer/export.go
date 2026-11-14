package importer

import (
	"fmt"
	"strconv"
	"strings"
)

type command struct {
	Line int
	Path string
	Verb string

	Name string
	Find []arg
	Args []arg

	Unset []string
}

type arg struct {
	Name, Value string
}

func argValue(args []arg, name string) (string, bool) {
	for _, a := range args {
		if a.Name == name {
			return a.Value, true
		}
	}
	return "", false
}

func tokens(line string) ([]string, error) {
	var out []string
	var b strings.Builder
	inQuote, escaped := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case escaped:
			escaped = false
			b.WriteByte(c)
		case c == '\\':
			escaped = true
			b.WriteByte(c)
		case c == '"':
			inQuote = !inQuote
			b.WriteByte(c)
		case c == ' ' && !inQuote:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteByte(c)
		}
	}
	if inQuote {
		return nil, fmt.Errorf("unterminated quote")
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out, nil
}

func unquote(v string) string {
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return v
	}
	v = v[1 : len(v)-1]
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] != '\\' || i+1 == len(v) {
			b.WriteByte(v[i])
			continue
		}
		i++
		if i+1 < len(v) && isHex(v[i]) && isHex(v[i+1]) {
			n, _ := strconv.ParseUint(v[i:i+2], 16, 8)
			b.WriteByte(byte(n))
			i++
			continue
		}
		switch v[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case '_':
			b.WriteByte(' ')
		default:
			b.WriteByte(v[i])
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'F' || c >= 'a' && c <= 'f'
}

func parseArgs(toks []string) (out []arg, unset []string, err error) {
	prefix := ""
	for _, t := range toks {
		if strings.HasPrefix(t, "!") && !strings.Contains(t, "=") {
			unset = append(unset, t[1:])
			continue
		}
		i := strings.IndexByte(t, '=')
		if i <= 0 {
			return nil, nil, fmt.Errorf("argument %q has no value", t)
		}
		name := t[:i]
		if strings.HasPrefix(name, ".") {
			if prefix == "" {
				return nil, nil, fmt.Errorf("argument %q continues no dotted name", t)
			}
			name = prefix + name
		} else if j := strings.IndexByte(name, '.'); j > 0 {
			prefix = name[:j]
		}
		out = append(out, arg{Name: name, Value: unquote(t[i+1:])})
	}
	return out, unset, nil
}

func parseExport(text string, isMenu func(string) bool) ([]command, []string) {
	var cmds []command
	var problems []string
	current := ""
	for n, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		bad := func(msg string) { problems = append(problems, fmt.Sprintf("export line %d: %s: %s", n+1, msg, line)) }
		var toks []string
		var err error
		if strings.HasPrefix(line, "/") {
			toks, err = tokens(line[1:])
		} else if current != "" {
			toks, err = tokens(strings.ReplaceAll(strings.TrimPrefix(current, "/"), "/", " ") + " " + line)
		} else {
			bad("no menu")
			continue
		}
		if err != nil {
			bad(err.Error())
			continue
		}

		path, rest := "", toks
		for i := len(toks); i > 0; i-- {
			if p := "/" + strings.Join(toks[:i], "/"); isMenu(p) {
				path, rest = p, toks[i:]
				break
			}
		}
		if path == "" {
			bad("unknown menu")
			continue
		}
		if len(rest) == 0 {
			current = path
			continue
		}
		current = ""
		cmd := command{Line: n + 1, Path: path, Verb: rest[0]}
		rest = rest[1:]
		switch cmd.Verb {
		case "add":
		case "set":
			switch {
			case len(rest) > 1 && rest[0] == "[" && rest[1] == "find":
				end := -1
				for i, t := range rest {
					if t == "]" {
						end = i
						break
					}
				}
				if end < 0 {
					bad("unterminated [ find ]")
					continue
				}
				if cmd.Find, _, err = parseArgs(rest[2:end]); err != nil {
					bad(err.Error())
					continue
				}
				if cmd.Find == nil {
					cmd.Find = []arg{}
				}
				rest = rest[end+1:]
			case len(rest) > 0 && !strings.Contains(rest[0], "=") && !strings.HasPrefix(rest[0], "!"):
				cmd.Name = unquote(rest[0])
				rest = rest[1:]
			}
		default:
			bad("verb " + cmd.Verb + " is not add or set")
			continue
		}
		if cmd.Args, cmd.Unset, err = parseArgs(rest); err != nil {
			bad(err.Error())
			continue
		}
		cmds = append(cmds, cmd)
	}
	return cmds, problems
}
