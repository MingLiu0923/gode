//go:build !windows

package lsp

import "testing"

func TestParseProcessTreeMemoryIsolatesWindowTrees(t *testing.T) {
	// Simulated `ps -axo pid=,ppid=,rss=` output containing:
	// - Window 1 gopls (pid 1000, 120 MiB) + telemetry child (pid 1001, 18 MiB)
	// - Window 2 gopls (pid 2000, 620 MiB) + telemetry child (pid 2001, 20 MiB)
	// - Unrelated VS Code gopls (pid 9000, 900 MiB) + child (pid 9001, 30 MiB)
	psOut := `
 1000   500 122880
 1001  1000  18432
 2000   500 634880
 2001  2000  20480
 9000   800 921600
 9001  9000  30720
`
	got := parseProcessTreeMemory(psOut, []int{1000, 2000, 40404})
	if len(got) != 2 {
		t.Fatalf("expected 2 matched roots (excluding missing 40404 and unrelated 9000), got %+v", got)
	}
	if got[1000].ProcessCount != 2 || got[1000].TotalRSSBytes != (122880+18432)*1024 {
		t.Fatalf("window 1 stats = %+v, want 2 procs / %d bytes", got[1000], (122880+18432)*1024)
	}
	if got[2000].ProcessCount != 2 || got[2000].TotalRSSBytes != (634880+20480)*1024 {
		t.Fatalf("window 2 stats = %+v, want 2 procs / %d bytes", got[2000], (634880+20480)*1024)
	}
	if _, leaked := got[9000]; leaked {
		t.Fatalf("unrelated editor gopls pid 9000 must not appear in results")
	}
}
