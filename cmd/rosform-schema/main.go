// Command rosform-schema extracts the RouterOS command tree through /console/inspect and writes the
// normalised rosform schema.
//
//	rosform-schema script [-shallow] [-measure] [root...]
//	    print the RouterOS inspect script for the given roots ("ip,firewall"; none means the
//	    whole tree); its output is a recording
//	rosform-schema record -transport rest|ssh [connection flags] [-root r]... -o recording.txt
//	    walk a live router (read-only inspect requests) and save the recording
//	rosform-schema build -resource resource.txt -o schema.json recording...
//	    build the schema from recordings, offline
//	rosform-schema extract -transport rest|ssh [connection flags] [-source name] [-recording recording.txt] -o schema.json
//	    record and build in one go
//	rosform-schema merge -o schema.json base.json extra.json...
//	    add the menus only the extra schemas have to base (packages the base router lacks)
//	rosform-schema diff [-merged schema.json] schema.json reference.json
//	    list what the reference has that the schema lacks or has otherwise; fails when a menu,
//	    command or property is missing, unless the merged schema takes it from the reference's
//	    router
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/bakedChicken/rosform/internal/schema"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "rosform-schema:", err)
		os.Exit(1)
	}
}

const usage = "usage: rosform-schema script|record|build|extract|merge|diff [flags]"

func run(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "script":
		return runScript(args[1:], stdout)
	case "record":
		return runRecord(ctx, args[1:], stdout)
	case "build":
		return runBuild(args[1:], stdout)
	case "extract":
		return runExtract(ctx, args[1:], stdout)
	case "merge":
		return runMerge(args[1:], stdout)
	case "diff":
		return runDiff(args[1:], stdout)
	default:
		return errors.New(usage)
	}
}

func runScript(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("script", flag.ContinueOnError)
	shallow := fs.Bool("shallow", false, "list only the roots, not the menus below them")
	measure := fs.Bool("measure", false, "print the size of the recording instead of the recording")
	if err := fs.Parse(args); err != nil {
		return err
	}
	roots := fs.Args()
	if len(roots) == 0 {
		roots = []string{""}
	}
	s := schema.Script(roots, !*shallow)
	if *measure {
		s = schema.MeasureScript(roots, !*shallow)
	}
	_, err := fmt.Fprintln(stdout, s)
	return err
}

type rootList []string

func (r *rootList) String() string     { return strings.Join(*r, " ") }
func (r *rootList) Set(v string) error { *r = append(*r, v); return nil }

type conn struct {
	transport, url, host, user, password string
	insecure                             bool
	timeout                              time.Duration
	roots                                rootList
	skipSyntax                           string
}

func connFlags(fs *flag.FlagSet) *conn {
	c := &conn{}
	fs.StringVar(&c.transport, "transport", "rest", "rest or ssh")
	fs.StringVar(&c.url, "url", "", "REST base URL, such as https://192.0.2.1")
	fs.StringVar(&c.host, "host", "", "SSH destination, such as admin@192.0.2.1")
	fs.StringVar(&c.user, "user", "admin", "REST user")
	fs.StringVar(&c.password, "password-env", "ROSFORM_PASSWORD", "environment variable that holds the REST password")
	fs.BoolVar(&c.insecure, "insecure", false, "accept any TLS certificate (CHR test VMs)")
	fs.DurationVar(&c.timeout, "timeout", 30*time.Second, "REST request timeout")
	fs.Var(&c.roots, "root", "inspect path to walk, such as ip,firewall (repeatable; default the whole tree)")
	fs.StringVar(&c.skipSyntax, "skip-syntax", "", "REST: comma-separated argument names whose syntax is not requested")
	return c
}

func (c *conn) recorder() (schema.Recorder, error) {
	switch c.transport {
	case "rest":
		if c.url == "" {
			return nil, errors.New("-url is required for the rest transport")
		}
		hc := &http.Client{Timeout: c.timeout}
		if c.insecure {
			hc.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // opt-in for test VMs
		}
		var skip []string
		if c.skipSyntax != "" {
			skip = strings.Split(c.skipSyntax, ",")
		}
		return &schema.REST{BaseURL: c.url, User: c.user, Password: os.Getenv(c.password), Client: hc, SkipSyntax: skip}, nil
	case "ssh":
		if c.host == "" {
			return nil, errors.New("-host is required for the ssh transport")
		}
		return &schema.SSH{Destination: c.host}, nil
	default:
		return nil, fmt.Errorf("unknown transport %q", c.transport)
	}
}

func (c *conn) rootPaths() []string {
	if len(c.roots) == 0 {
		return []string{""}
	}
	return c.roots
}

func runRecord(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("record", flag.ContinueOnError)
	c := connFlags(fs)
	out := fs.String("o", "", "recording file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	r, err := c.recorder()
	if err != nil {
		return err
	}
	rec, err := r.Record(ctx, c.rootPaths())
	if err != nil {
		return err
	}
	return writeTo(*out, stdout, rec.WriteTo)
}

func runExtract(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	c := connFlags(fs)
	out := fs.String("o", "", "schema file (default stdout)")
	source := fs.String("source", "", "name of the router, recorded as the source of every menu")
	recording := fs.String("recording", "", "also save the recording to this file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	r, err := c.recorder()
	if err != nil {
		return err
	}
	version, err := r.Version(ctx)
	if err != nil {
		return err
	}
	rec, err := r.Record(ctx, c.rootPaths())
	if err != nil {
		return err
	}
	if *recording != "" {
		if err := writeTo(*recording, stdout, rec.WriteTo); err != nil {
			return err
		}
	}
	s := schema.Build(version, rec)
	s.SetSource(*source)
	return writeTo(*out, stdout, s.WriteTo)
}

func runBuild(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	resource := fs.String("resource", "", "saved output of /system resource print (gives the version)")
	version := fs.String("version", "", "RouterOS version, when there is no -resource file")
	source := fs.String("source", "", "name of the router, recorded as the source of every menu")
	out := fs.String("o", "", "schema file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *resource != "" {
		b, err := os.ReadFile(*resource)
		if err != nil {
			return err
		}
		v, err := schema.ParseResourceVersion(string(b))
		if err != nil {
			return err
		}
		*version = v
	}
	if *version == "" {
		return errors.New("-resource or -version is required")
	}
	if fs.NArg() == 0 {
		return errors.New("no recording files given")
	}
	rec := schema.NewRecording()
	for _, path := range fs.Args() {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		err = rec.Parse(f)
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	s := schema.Build(*version, rec)
	s.SetSource(*source)
	return writeTo(*out, stdout, s.WriteTo)
}

func readSchema(path string) (*schema.Schema, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s schema.Schema
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, nil
}

func runMerge(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("merge", flag.ContinueOnError)
	out := fs.String("o", "", "schema file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("merge needs a base schema and at least one extra schema")
	}
	s, err := readSchema(fs.Arg(0))
	if err != nil {
		return err
	}
	for _, path := range fs.Args()[1:] {
		extra, err := readSchema(path)
		if err != nil {
			return err
		}
		if extra.RouterOS != s.RouterOS {
			return fmt.Errorf("%s is RouterOS %s, the base is %s", path, extra.RouterOS, s.RouterOS)
		}
		s = schema.Merge(s, extra)
	}
	return writeTo(*out, stdout, s.WriteTo)
}

func runDiff(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	mergedPath := fs.String("merged", "", "merged schema: what it takes from the reference's router may be missing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("diff needs a schema and a reference schema")
	}
	s, err := readSchema(fs.Arg(0))
	if err != nil {
		return err
	}
	ref, err := readSchema(fs.Arg(1))
	if err != nil {
		return err
	}
	var merged *schema.Schema
	if *mergedPath != "" {
		if merged, err = readSchema(*mergedPath); err != nil {
			return err
		}
	}
	// A missing menu, command or property is allowed when the merged schema takes it from the
	// reference's router.
	allowed := func(d schema.Difference) bool {
		if merged == nil {
			return false
		}
		m, ok := merged.Menu(d.Path)
		rm, _ := ref.Menu(d.Path)
		if !ok || rm.Source == "" {
			return false
		}
		switch d.What {
		case "menu":
			return m.Source == rm.Source
		case "command":
			return m.CommandSources[d.Name] == rm.Source
		case "property":
			p, ok := m.Property(d.Name)
			return ok && p.Source == rm.Source
		}
		return false
	}
	failed := 0
	for _, d := range schema.Compare(s, ref) {
		mark := " "
		switch {
		case d.Missing() && allowed(d):
			mark = "~" // missing, taken from the reference in the merged schema
		case d.Missing():
			mark = "!"
			failed++
		}
		if _, err := fmt.Fprintf(stdout, "%s %s\n", mark, d); err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d menus, commands or properties of %s are missing from %s", failed, fs.Arg(1), fs.Arg(0))
	}
	return nil
}

func writeTo(path string, stdout io.Writer, write func(io.Writer) (int64, error)) error {
	if path == "" {
		_, err := write(stdout)
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err := write(f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
