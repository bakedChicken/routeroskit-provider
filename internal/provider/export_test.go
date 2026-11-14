package provider

import (
	"bytes"
	"flag"
	"os"
	"testing"
)

var update = flag.Bool("update", false, "rewrite schema/routeros-7.25.resources.json")

func TestResourceMapIsCommitted(t *testing.T) {
	want, err := ResourceMap()
	if err != nil {
		t.Fatal(err)
	}
	const file = "../../schema/routeros-7.25.resources.json"
	if *update {
		if err := os.WriteFile(file, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not what the provider generates; rerun with -update", file)
	}
}
