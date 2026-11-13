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
//	rosform-schema extract -transport rest|ssh [connection flags] -o schema.json
//	    record and build in one go
package main

import (
	"context"
	"crypto/tls"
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

const usage = "usage: rosform-schema script|record|build|extract [flags]"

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
		return &schema.REST{BaseURL: c.url, User: c.user, Password: os.Getenv(c.password), Client: hc}, nil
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
	return writeTo(*out, stdout, schema.Build(version, rec).WriteTo)
}

func runBuild(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	resource := fs.String("resource", "", "saved output of /system resource print (gives the version)")
	version := fs.String("version", "", "RouterOS version, when there is no -resource file")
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
	return writeTo(*out, stdout, schema.Build(*version, rec).WriteTo)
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
