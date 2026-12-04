package gen

import (
	"os"
	"path/filepath"
	"testing"
)

const specPath = "../../openapi.json"

// The committed *_gen.go files must be what the spec generates: run `go generate ./...` after
// the spec changes.
func TestGeneratedCodeIsCurrent(t *testing.T) {
	if _, err := os.Stat(specPath); err != nil {
		t.Skip("no openapi.json in the SDK root")
	}
	stale, err := Run(specPath, "../..", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) > 0 {
		t.Fatalf("stale generated files %v: run go generate ./...", stale)
	}
}

func TestGenerateIsDeterministic(t *testing.T) {
	spec, err := os.ReadFile(specPath)
	if err != nil {
		t.Skip("no spec")
	}
	a, err := Generate(spec)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(spec)
	for name := range a {
		if string(a[name]) != string(b[name]) {
			t.Errorf("%s differs between runs", name)
		}
	}
	if _, ok := a["stream_gen.go"]; ok {
		t.Error("the stream tag must not get a service")
	}
}

func TestStaleFileIsReported(t *testing.T) {
	spec, err := os.ReadFile(specPath)
	if err != nil {
		t.Skip("no spec")
	}
	dir := t.TempDir()
	sp := filepath.Join(dir, "openapi.json")
	if err := os.WriteFile(sp, spec, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(sp, dir, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixtures_gen.go"), []byte("package sportsapi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old_gen.go"), []byte("package sportsapi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale, err := Run(sp, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 2 || stale[0] != "fixtures_gen.go" || stale[1] != "old_gen.go" {
		t.Errorf("stale = %v", stale)
	}
}
