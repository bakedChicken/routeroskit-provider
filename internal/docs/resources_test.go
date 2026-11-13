package docs

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

var update = flag.Bool("update", false, "rewrite docs/resources")

const dir = "../../docs/resources"

// TestReferenceIsCommitted: docs/resources is what the generator writes, file for file.
// Rewrite it with go run ./cmd/rosform-docs (or go test ./internal/docs -update).
func TestReferenceIsCommitted(t *testing.T) {
	files, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := Write(dir, files); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var committed []string
	for _, e := range entries {
		committed = append(committed, e.Name())
	}
	var want []string
	for name := range files {
		want = append(want, name)
	}
	sort.Strings(want)
	if !equal(committed, want) {
		t.Fatalf("docs/resources holds %v, want %v; run go run ./cmd/rosform-docs", committed, want)
	}
	for _, name := range want {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, files[name]) {
			t.Errorf("docs/resources/%s is not what the generator writes; run go run ./cmd/rosform-docs", name)
		}
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
