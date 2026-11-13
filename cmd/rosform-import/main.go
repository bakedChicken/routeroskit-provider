// Command rosform-import reads a RouterOS router over REST and writes its configuration as a
// rosform Nix module and as OpenTofu import blocks that adopt every item into state:
//
//	ROSFORM_PASSWORD=... rosform-import -url https://192.0.2.1 -username admin \
//	  -nix router.nix -imports imports.tf.json
//
// It only reads: the export it takes is written to a file on the router, read and removed.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/bakedChicken/rosform/internal/client"
	"github.com/bakedChicken/rosform/internal/importer"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "rosform-import:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("rosform-import", flag.ContinueOnError)
	url := fs.String("url", os.Getenv("ROSFORM_URL"), "router base URL, such as https://192.0.2.1 (default $ROSFORM_URL)")
	user := fs.String("username", envOr("ROSFORM_USERNAME", "admin"), "RouterOS user (default $ROSFORM_USERNAME, else admin)")
	passwordFile := fs.String("password-file", os.Getenv("ROSFORM_PASSWORD_FILE"), "file holding the password (default $ROSFORM_PASSWORD_FILE; else $ROSFORM_PASSWORD)")
	insecure := fs.Bool("insecure", false, "skip TLS certificate verification")
	exportFile := fs.String("export", "", "read this terse export (/export terse) instead of exporting on the router")
	nixOut := fs.String("nix", "router.nix", "the Nix module to write")
	importsOut := fs.String("imports", "imports.tf.json", "the OpenTofu import blocks to write")
	timeout := fs.Duration("timeout", 30*time.Second, "timeout of each REST request")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *url == "" {
		return fmt.Errorf("-url or $ROSFORM_URL is required")
	}
	password := os.Getenv("ROSFORM_PASSWORD")
	if *passwordFile != "" {
		b, err := os.ReadFile(*passwordFile)
		if err != nil {
			return err
		}
		password = strings.TrimRight(string(b), "\r\n")
	}
	c, err := client.New(client.Config{URL: *url, Username: *user, Password: password, Insecure: *insecure, Timeout: *timeout})
	if err != nil {
		return err
	}
	ctx := context.Background()
	var export string
	if *exportFile != "" {
		b, err := os.ReadFile(*exportFile)
		if err != nil {
			return err
		}
		export = string(b)
	} else if export, err = importer.FetchExport(ctx, c); err != nil {
		return err
	}
	res, err := importer.Run(ctx, c, export)
	if err != nil {
		return err
	}
	imports, err := res.ImportsJSON()
	if err != nil {
		return err
	}
	if err := os.WriteFile(*nixOut, []byte(res.Nix), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(*importsOut, imports, 0o644); err != nil {
		return err
	}
	imported, skipped := 0, 0
	for _, m := range res.Menus {
		if m.Skipped != "" {
			skipped++
			fmt.Printf("skipped  %s: %s\n", m.Path, m.Skipped)
		} else {
			imported++
			fmt.Printf("imported %s: %d\n", m.Path, m.Entries)
		}
	}
	for _, p := range res.Problems {
		fmt.Println("problem ", p)
	}
	fmt.Printf("%d menus imported, %d skipped, %d problems, %d import blocks\n", imported, skipped, len(res.Problems), len(res.Imports))
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
