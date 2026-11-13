// Command rosform-docs writes the resource reference (docs/resources/*.org) from the embedded
// RouterOS schema. go test ./internal/docs fails when the committed reference differs.
package main

import (
	"flag"
	"log"

	"github.com/bakedChicken/rosform/internal/docs"
)

func main() {
	out := flag.String("o", "docs/resources", "directory to write the .org files to")
	flag.Parse()
	files, err := docs.Files()
	if err != nil {
		log.Fatal(err)
	}
	if err := docs.Write(*out, files); err != nil {
		log.Fatal(err)
	}
}
