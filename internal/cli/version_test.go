package cli

import (
	"runtime/debug"
	"testing"
)

func TestVersionFrom(t *testing.T) {
	info := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: v}}, true
		}
	}
	none := func() (*debug.BuildInfo, bool) { return nil, false }
	cases := []struct {
		name   string
		linked string
		read   func() (*debug.BuildInfo, bool)
		want   string
	}{
		{"release build keeps its linked version", "1.2.3", info("v9.9.9"), "1.2.3"},
		{"go install reports the module version", "dev", info("v1.0.1"), "1.0.1"},
		{"a source checkout stays dev", "dev", info("(devel)"), "dev"},
		{"no build info stays dev", "dev", none, "dev"},
	}
	for _, c := range cases {
		if got := versionFrom(c.linked, c.read); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
