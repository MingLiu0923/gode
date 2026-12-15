package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAICheckpointPathAndPruneStaleFiles(t *testing.T) {
	p1 := AICheckpointPath("/tmp/project-alpha")
	p2 := AICheckpointPath("/tmp/project-alpha/")
	if p1 != p2 {
		t.Fatalf("AICheckpointPath not normalized: %q vs %q", p1, p2)
	}
	if !strings.HasSuffix(p1, "-ai-checkpoints.json.gz") {
		t.Fatalf("AICheckpointPath = %q, want suffix -ai-checkpoints.json.gz", p1)
	}

	dir := t.TempDir()
	keep := filepath.Join(dir, "keep-ai-checkpoints.json.gz")
	stale := filepath.Join(dir, "stale-ai-checkpoints.json.gz")
	recent := filepath.Join(dir, "recent-ai-checkpoints.json.gz")
	other := filepath.Join(dir, "other.json")

	for _, f := range []string{keep, stale, recent, other} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}

	oldTime := time.Now().Add(-45 * 24 * time.Hour)
	for _, f := range []string{keep, stale, other} {
		if err := os.Chtimes(f, oldTime, oldTime); err != nil {
			t.Fatalf("chtimes %s: %v", f, err)
		}
	}

	PruneStaleAICheckpointFiles(keep, 30*24*time.Hour)

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected stale checkpoint file to be pruned, stat err = %v", err)
	}
	for _, mustExist := range []string{keep, recent, other} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected %s to be preserved, err = %v", filepath.Base(mustExist), err)
		}
	}
}
