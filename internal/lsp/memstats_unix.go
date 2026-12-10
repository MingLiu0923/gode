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

// QueryProcessTreeMemory samples live RSS memory for each specified root PID and
// all of its descendant child processes (such as gopls telemetry helpers) in a
// single `ps` pass. Unrelated processes on the host (e.g. VS Code's gopls) are
// completely ignored.
func QueryProcessTreeMemory(ctx context.Context, rootPIDs []int) map[int]GoplsMemoryStats {
	validRoots := normalizePositivePIDs(rootPIDs)
	if len(validRoots) == 0 {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
	}
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,rss=").Output()
	if err != nil {
		return nil
	}
	return parseProcessTreeMemory(string(out), validRoots)
}

func normalizePositivePIDs(pids []int) []int {
	if len(pids) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(pids))
	out := make([]int, 0, len(pids))
	for _, pid := range pids {
		if pid > 0 && !seen[pid] {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	return out
}

func parseProcessTreeMemory(psOutput string, rootPIDs []int) map[int]GoplsMemoryStats {
	roots := normalizePositivePIDs(rootPIDs)
	if len(roots) == 0 {
		return nil
	}
	rssByPID := make(map[int]int64)
	children := make(map[int][]int)
	for _, line := range strings.Split(psOutput, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		rssKB, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil || pid <= 0 {
			continue
		}
		if rssKB > 0 {
			rssByPID[pid] = rssKB * 1024
		}
		if ppid > 0 && ppid != pid {
			children[ppid] = append(children[ppid], pid)
		}
	}

	res := make(map[int]GoplsMemoryStats, len(roots))
	for _, root := range roots {
		if _, alive := rssByPID[root]; !alive {
			continue
		}
		var st GoplsMemoryStats
		visited := map[int]bool{root: true}
		queue := []int{root}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if rss, ok := rssByPID[cur]; ok && rss > 0 {
				st.TotalRSSBytes += rss
				st.ProcessCount++
			}
			for _, ch := range children[cur] {
				if !visited[ch] {
					visited[ch] = true
					queue = append(queue, ch)
				}
			}
		}
		if st.ProcessCount > 0 {
			res[root] = st
		}
	}
	return res
}
