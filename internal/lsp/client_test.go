package lsp

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEnsureEnvPathDir(t *testing.T) {
	env := []string{"HOME=/Users/dev", "PATH=/usr/bin:/bin"}
	got := ensureEnvPathDir(env, "/Users/dev/.g/go/bin")
	var pathVal string
	for _, kv := range got {
		if strings.HasPrefix(kv, "PATH=") {
			pathVal = kv[len("PATH="):]
		}
	}
	parts := filepath.SplitList(pathVal)
	if len(parts) != 3 || parts[0] != "/Users/dev/.g/go/bin" {
		t.Fatalf("expected prepended dir in PATH, got %q", pathVal)
	}

	// Idempotent when already present.
	got2 := ensureEnvPathDir(got, "/Users/dev/.g/go/bin")
	for _, kv := range got2 {
		if strings.HasPrefix(kv, "PATH=") {
			if kv[len("PATH="):] != pathVal {
				t.Fatalf("expected idempotent PATH, got %q vs %q", kv[len("PATH="):], pathVal)
			}
		}
	}
}

func TestDefaultGoplsSettingsIncludesFiltersAndBuildFlags(t *testing.T) {
	c := &Client{buildFlags: []string{"-mod=readonly"}}
	opts := c.defaultGoplsSettings()
	filters, ok := opts["directoryFilters"].([]string)
	if !ok || !slices.Contains(filters, "-**/node_modules") || !slices.Contains(filters, "-**/vendor") {
		t.Fatalf("unexpected directoryFilters: %#v", opts["directoryFilters"])
	}
	flags, ok := opts["buildFlags"].([]string)
	if !ok || !slices.Equal(flags, []string{"-mod=readonly"}) {
		t.Fatalf("unexpected buildFlags: %#v", opts["buildFlags"])
	}
	if opts["diagnosticsDelay"] != "400ms" {
		t.Fatalf("unexpected diagnosticsDelay: %#v", opts["diagnosticsDelay"])
	}
}
