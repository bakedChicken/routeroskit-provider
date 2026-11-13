// Command terraform-provider-rosform is the OpenTofu/Terraform provider for MikroTik RouterOS.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/bakedChicken/rosform/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// address is the provider's source address; local builds install it under this name.
const address = "registry.opentofu.org/bakedchicken/rosform"

func main() {
	debug := flag.Bool("debug", false, "run with support for debuggers (delve)")
	flag.Parse()
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: address,
		Debug:   *debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
