//go:build windows

package lsp

import (
	"context"
	"encoding/csv"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// QueryGoplsMemory inspects live gopls.exe working set memory via tasklist on Windows.
func QueryGoplsMemory(ctx context.Context) GoplsMemoryStats {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
	}
	out, err := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq gopls.exe", "/FO", "CSV", "/NH").Output()
	if err != nil {
		return GoplsMemoryStats{}
	}
	r := csv.NewReader(strings.NewReader(string(out)))
	rows, err := r.ReadAll()
	if err != nil {
		return GoplsMemoryStats{}
	}
	var stats GoplsMemoryStats
	for _, row := range rows {
		if len(row) < 5 || !strings.EqualFold(strings.TrimSpace(row[0]), "gopls.exe") {
			continue
		}
		raw := strings.TrimSpace(row[4])
		var digits strings.Builder
		for _, ch := range raw {
			if ch >= '0' && ch <= '9' {
				digits.WriteRune(ch)
			}
		}
		kb, convErr := strconv.ParseInt(digits.String(), 10, 64)
		if convErr != nil || kb <= 0 {
			continue
		}
		stats.TotalRSSBytes += kb * 1024
		stats.ProcessCount++
	}
	return stats
}
