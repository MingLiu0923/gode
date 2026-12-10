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

// QueryProcessTreeMemory samples live working set memory for the requested PIDs
// on Windows via tasklist, ignoring unrelated gopls instances on the host.
func QueryProcessTreeMemory(ctx context.Context, rootPIDs []int) map[int]GoplsMemoryStats {
	want := make(map[int]bool, len(rootPIDs))
	for _, pid := range rootPIDs {
		if pid > 0 {
			want[pid] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
	}
	out, err := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq gopls.exe", "/FO", "CSV", "/NH").Output()
	if err != nil {
		return nil
	}
	return parseTasklistPIDMemory(string(out), want)
}

func parseTasklistPIDMemory(csvOutput string, want map[int]bool) map[int]GoplsMemoryStats {
	r := csv.NewReader(strings.NewReader(csvOutput))
	rows, err := r.ReadAll()
	if err != nil {
		return nil
	}
	res := make(map[int]GoplsMemoryStats, len(want))
	for _, row := range rows {
		if len(row) < 5 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(row[1]))
		if err != nil || !want[pid] {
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
		res[pid] = GoplsMemoryStats{
			TotalRSSBytes: kb * 1024,
			ProcessCount:  1,
		}
	}
	return res
}
