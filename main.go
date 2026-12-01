// The OpenTofu provider for secret-bunker-iroh.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/fables-for-robots/terraform-provider-secretbunker/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
)

// version is set by the linker in a release.
var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "run so that a debugger can attach")
	flag.Parse()
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.opentofu.org/fables-for-robots/secretbunker",
		Debug:   *debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
