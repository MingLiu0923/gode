//go:build !windows

package lsp

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// QueryGoplsMemory inspects live gopls process RSS via `ps` (covering both
// direct gopls processes and the shared `-remote=auto` background daemon).
// Returns zero stats gracefully when process listing is unavailable.
func QueryGoplsMemory(ctx context.Context) GoplsMemoryStats {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
	}
	out, err := exec.CommandContext(ctx, "ps", "-axo", "rss=,comm=,args=").Output()
	if err != nil {
		return GoplsMemoryStats{}
	}
	var stats GoplsMemoryStats
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		commBase := filepath.Base(fields[1])
		isGopls := strings.EqualFold(commBase, "gopls")
		if !isGopls && len(fields) >= 3 {
			arg0Base := filepath.Base(fields[2])
			isGopls = strings.EqualFold(arg0Base, "gopls")
		}
		if !isGopls {
			continue
		}
		rssKB, convErr := strconv.ParseInt(fields[0], 10, 64)
		if convErr != nil || rssKB <= 0 {
			continue
		}
		stats.TotalRSSBytes += rssKB * 1024
		stats.ProcessCount++
	}
	return stats
}
