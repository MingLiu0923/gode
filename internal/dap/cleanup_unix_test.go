//go:build !windows

package dap

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// slowBuildMain returns a main package that takes the compiler a few seconds to build
// (longer than Close's disconnect + reap timeouts), with a unique constant so the build
// cache can never satisfy it.
func slowBuildMain() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tx := %d\n", time.Now().UnixNano())
	for i := 0; i < 60000; i++ {
		fmt.Fprintf(&sb, "\tx = x*31 + %d\n\tif x%%7 == %d {\n\t\tx++\n\t}\n", i, i%7)
	}
	sb.WriteString("\tfmt.Println(x)\n}\n")
	return sb.String()
}

// processesMentioning lists running processes whose command line contains s.
func processesMentioning(t *testing.T, s string) []string {
	t.Helper()
	out, err := exec.Command("ps", "-A", "-ww", "-o", "args=").Output()
	if err != nil {
		t.Skipf("ps unavailable: %v", err)
	}
	var hits []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, s) {
			hits = append(hits, strings.TrimSpace(line))
		}
	}
	return hits
}

// TestCancelDuringBuildLeavesNoOrphansOrTempFiles: cancelling a launch while dlv is
// still compiling must take dlv's `go build` down with it; an orphaned build would
// otherwise write the gode-dlv-* binary after the session already cleaned up.
func TestCancelDuringBuildLeavesNoOrphansOrTempFiles(t *testing.T) {
	requireDlv(t)
	dir := writeModule(t, map[string]string{
		"go.mod":  "module example.com/slowbuild\n\ngo 1.24\n",
		"main.go": slowBuildMain(),
	})
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	_, err := Start(ctx, dir, LaunchConfig{Mode: "debug", Program: "."}, nil, func(s Snapshot) {
		if lastLineHasPrefix(s.Output, "Building") {
			once.Do(cancel)
		}
	})
	if err == nil {
		t.Fatalf("expected Start to fail after being cancelled during the build")
	}

	marker := tmp + string(filepath.Separator)
	deadline := time.Now().Add(time.Second)
	for {
		procs := processesMentioning(t, marker)
		if len(procs) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cancelled launch left build processes running:\n%s", strings.Join(procs, "\n"))
		}
		time.Sleep(50 * time.Millisecond)
	}
	entries, _ := os.ReadDir(tmp)
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "gode-dlv-") {
			t.Fatalf("cancelled launch leaked temp entry %s", ent.Name())
		}
	}
}
