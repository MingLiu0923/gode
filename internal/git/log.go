package git

import (
	"context"
	"strconv"
	"strings"
)

// Commit describes one entry in the Git Log Commit Graph.
type Commit struct {
	SHA     string
	FullSHA string
	Parents []string
	Refs    []string
	Subject string
	Author  string
	TimeAgo string
	Lane    int // Computed visual lane index (0..4) for commit graph
}

// CommitFile describes one changed file in a commit detail card.
type CommitFile struct {
	RelPath string
	Status  string // "M", "A", "D", "R"
	Added   int
	Deleted int
}

// Log fetches commits (optionally scoped to branchFilter and search query) and
// assigns visual lanes for the commit graph.
func (r *Repo) Log(ctx context.Context, limit int, branchFilter, query string) []Commit {
	if limit <= 0 {
		limit = 60
	}
	args := []string{
		"log",
		"-n", strconv.Itoa(limit),
		"--format=%h\t%H\t%P\t%D\t%an\t%cr\t%s",
	}
	bf := strings.TrimSpace(branchFilter)
	if bf != "" && bf != "ALL" {
		args = append(args, bf)
	} else {
		args = append(args, "--all")
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "--grep="+q, "-i")
	}

	out, err := r.run(ctx, args...)
	if err != nil {
		return nil
	}

	var commits []Commit
	// Track active lanes by expected next full SHA for simple clean topology lanes.
	lanes := []string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 7)
		if len(parts) < 7 {
			continue
		}
		var parents []string
		if strings.TrimSpace(parts[2]) != "" {
			parents = strings.Fields(parts[2])
		}
		var refs []string
		if strings.TrimSpace(parts[3]) != "" {
			for _, ref := range strings.Split(parts[3], ",") {
				ref = strings.TrimSpace(ref)
				if ref != "" {
					refs = append(refs, ref)
				}
			}
		}

		fullSHA := parts[1]
		lane := -1
		for i, expected := range lanes {
			if expected == fullSHA {
				lane = i
				break
			}
		}
		if lane < 0 {
			lane = len(lanes)
			lanes = append(lanes, fullSHA)
		}
		// Advance lane to first parent, allocate side lane for merge parents.
		if len(parents) > 0 {
			lanes[lane] = parents[0]
			for _, p2 := range parents[1:] {
				exists := false
				for _, l := range lanes {
					if l == p2 {
						exists = true
						break
					}
				}
				if !exists && len(lanes) < 5 {
					lanes = append(lanes, p2)
				}
			}
		} else {
			lanes[lane] = ""
		}

		commits = append(commits, Commit{
			SHA:     parts[0],
			FullSHA: fullSHA,
			Parents: parents,
			Refs:    refs,
			Author:  parts[4],
			TimeAgo: shortenRelTime(parts[5]),
			Subject: parts[6],
			Lane:    lane % 5,
		})
	}
	return commits
}

// CommitFiles returns the changed files and +/- stats for a commit SHA.
func (r *Repo) CommitFiles(ctx context.Context, sha string) []CommitFile {
	if sha == "" {
		return nil
	}
	statusMap := map[string]string{}
	if out, err := r.run(ctx, "show", "--name-status", "--format=", sha); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			fields := strings.Split(line, "\t")
			if len(fields) >= 2 {
				st := fields[0]
				if len(st) > 1 {
					st = st[:1]
				}
				statusMap[fields[len(fields)-1]] = st
			}
		}
	}

	out, err := r.run(ctx, "show", "--numstat", "--format=", sha)
	if err != nil {
		return nil
	}
	var files []CommitFile
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 3 {
			continue
		}
		add, _ := strconv.Atoi(fields[0])
		del, _ := strconv.Atoi(fields[1])
		p := fields[2]
		st := statusMap[p]
		if st == "" {
			st = "M"
		}
		files = append(files, CommitFile{
			RelPath: p,
			Status:  st,
			Added:   add,
			Deleted: del,
		})
	}
	return files
}
