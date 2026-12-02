package main

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	t.Parallel()
	module := func(version string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}}
	}
	for _, tt := range []struct {
		name     string
		injected string
		info     *debug.BuildInfo
		ok       bool
		want     string
	}{
		{"linker value wins", "v0.1.0", module("v9.9.9"), true, "v0.1.0"},
		{"injected dev wins over build info", "dev", module("v9.9.9"), true, "dev"},
		{"go install uses module version", "", module("v0.1.0"), true, "v0.1.0"},
		{"checkout build uses pseudo-version", "", module("v0.0.0-20261130095918-4394cc2a0262+dirty"), true, "v0.0.0-20261130095918-4394cc2a0262+dirty"},
		{"go run reports dev", "", module("(devel)"), true, "dev"},
		{"empty module version reports dev", "", module(""), true, "dev"},
		{"missing build info reports dev", "", nil, false, "dev"},
		{"build info flagged unavailable reports dev", "", module("v0.1.0"), false, "dev"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := resolveVersion(tt.injected, tt.info, tt.ok); got != tt.want {
				t.Fatalf("resolveVersion(%q) = %q, want %q", tt.injected, got, tt.want)
			}
		})
	}
}
