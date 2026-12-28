package gen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	a, err := Generate(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(spec, nil)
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

// callFormSpec is a minimal document: one operation with the given query parameters.
func callFormSpec(query string) []byte {
	return []byte(`{"paths":{"/v2/things/{id}":{"get":{"operationId":"things.get","summary":"A thing.","parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"integer"}}` + query + `],` +
		`"responses":{"200":{"content":{"application/json":{"schema":{"type":"object","properties":{"data":{"type":"string"},"meta":{"type":"object","properties":{}}}}}}}}}}},` +
		`"components":{"schemas":{"WsPing":{"type":"object","properties":{"type":{"type":"string","const":"ping"}}}}}}`)
}

// A parameter published as required keeps its plain field once it is optional: callers' code still compiles.
func TestOnceRequiredParamKeepsItsPlainField(t *testing.T) {
	files, err := Generate(callFormSpec(`,{"name":"season","in":"query","x-was-required":true,"schema":{"type":"integer"}},{"name":"kind","in":"query","x-was-required":true,"schema":{"type":"string"}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	src := string(files["things_gen.go"])
	for _, want := range []string{"Season int64 `json:\"-\"`", "if params.Season != 0 {", `if params.Kind != "" {`, "params *ThingsGetParams)", "params = &ThingsGetParams{}"} {
		if !strings.Contains(src, want) {
			t.Errorf("want %q in:\n%s", want, src)
		}
	}
}

// An operation generated without parameters keeps that call form when it gains optional ones; one that had
// parameters from the start, or gains a required one, takes a plain pointer.
func TestCallFormIsKept(t *testing.T) {
	const optional = `,{"name":"types","in":"query","schema":{"type":"string"}}`
	const required = `,{"name":"types","in":"query","required":true,"schema":{"type":"string"}}`
	locked := []byte(`{"operations":["things.get","gone.op"]}`)
	cases := []struct {
		name, query string
		lock        []byte
		want        string
	}{
		{"published without params, gains an optional one", optional, locked, "id int64, params ...*ThingsGetParams)"},
		{"never published without params", optional, nil, "id int64, params *ThingsGetParams)"},
		{"gains a required one", required, locked, "id int64, params *ThingsGetParams)"},
		{"no params", "", nil, "Get(ctx context.Context, id int64) ("},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files, err := Generate(callFormSpec(tc.query), tc.lock)
			if err != nil {
				t.Fatal(err)
			}
			if src := string(files["things_gen.go"]); !strings.Contains(src, tc.want) {
				t.Errorf("want %q in:\n%s", tc.want, src)
			}
		})
	}
	files, err := Generate(callFormSpec(""), locked)
	if err != nil {
		t.Fatal(err)
	}
	var l lock
	if err := json.Unmarshal(files[LockFile], &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Operations) != 2 || l.Operations[0] != "gone.op" || l.Operations[1] != "things.get" {
		t.Errorf("lock operations = %v, want the gone one kept: an entry never leaves", l.Operations)
	}
	// Removed, then brought back with an optional parameter: the kept entry keeps the published call form.
	removed := []byte(`{"paths":{},"components":{"schemas":{"WsPing":{"type":"object","properties":{"type":{"type":"string","const":"ping"}}}}}}`)
	if files, err = Generate(removed, []byte(`{"operations":["things.get"]}`)); err != nil {
		t.Fatal(err)
	}
	files, err = Generate(callFormSpec(optional), files[LockFile])
	if err != nil {
		t.Fatal(err)
	}
	if src := string(files["things_gen.go"]); !strings.Contains(src, "id int64, params ...*ThingsGetParams)") || !strings.Contains(src, "the first given is used") {
		t.Errorf("re-added operation lost its kept call form or its doc:\n%s", src)
	}
	files, err = Generate(callFormSpec(optional), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(files[LockFile], &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Operations) != 0 {
		t.Errorf("lock operations = %v, want none: the operation has parameters", l.Operations)
	}
}

// A component whose values have no single Go type is raw JSON. It must be an alias: a defined type on json.RawMessage
// loses its decoder (and encoder), so every answer holding one failed with "cannot unmarshal object" (2026-12-24).
func TestRawComponentsKeepTheirDecoder(t *testing.T) {
	spec := []byte(`{"paths":{},"components":{"schemas":{` +
		`"One":{"type":"object","properties":{"a":{"type":"string"}}},"Two":{"type":"object","properties":{"b":{"type":"string"}}},` +
		`"Either":{"anyOf":[{"$ref":"#/components/schemas/One"},{"$ref":"#/components/schemas/Two"}]},` +
		`"WsPing":{"type":"object","properties":{"type":{"type":"string","const":"ping"}}}}}}`)
	files, err := Generate(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if src := string(files["types_gen.go"]); !strings.Contains(src, "type Either = json.RawMessage") {
		t.Errorf("want an alias in:\n%s", src)
	}
}
