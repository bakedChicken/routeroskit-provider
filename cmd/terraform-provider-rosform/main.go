// Command terraform-provider-rosform is the OpenTofu/Terraform provider for MikroTik RouterOS.
//
// It is a stub until the provider core lands; it only reports its version.
package main

import (
	"fmt"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if _, err := fmt.Fprintf(os.Stdout, "terraform-provider-rosform %s\n", version); err != nil {
		os.Exit(1)
	}
}
