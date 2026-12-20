package gen

import (
	"encoding/json"
	"fmt"
	"sort"
)

// LockFile records the operations once generated without a params argument. A published call form never changes: such
// an operation, once it gains optional parameters, takes them variadic (Timeline(ctx, id, params ...*P)), so
// Timeline(ctx, id) still compiles. The generator keeps the file append-only: an operation joins while it has no
// parameters and never leaves, so one the API drops and later brings back keeps its published call form. The release
// diff (scripts/sdk-release.mjs) reads it, and the published copy, which catches an entry lost by hand.
const LockFile = "paramless-operations.json"

const lockDescription = "Operations generated without a params argument at some point. They keep that call form after gaining optional parameters (Go: variadic params; JS: an options-only overload). Written by the generator; read by the release diff."

type lock struct {
	Description string   `json:"description"`
	Operations  []string `json:"operations"`
}

// paramless is the lock's state during one generation: what it held, and what this spec generates without params.
type paramless struct {
	before map[string]bool
	now    map[string]bool
}

func parseLock(b []byte) (*paramless, error) {
	p := &paramless{before: map[string]bool{}, now: map[string]bool{}}
	if len(b) == 0 {
		return p, nil
	}
	var l lock
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", LockFile, err)
	}
	for _, id := range l.Operations {
		p.before[id] = true
	}
	return p, nil
}

// note records a generated operation; hasParams is whether it takes a params argument.
func (p *paramless) note(id string, hasParams bool) {
	if !hasParams {
		p.now[id] = true
	}
}

// keepsCallForm is whether an operation with only optional parameters takes them variadic.
func (p *paramless) keepsCallForm(id string) bool { return p.before[id] }

// render is the lock file after this generation: everything it held (an entry never leaves), plus every operation
// without parameters now; sorted.
func (p *paramless) render() ([]byte, error) {
	ids := []string{}
	for id := range p.before {
		ids = append(ids, id)
	}
	for id := range p.now {
		if !p.before[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	b, err := json.MarshalIndent(lock{Description: lockDescription, Operations: ids}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
