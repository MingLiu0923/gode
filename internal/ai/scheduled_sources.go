package ai

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ExternalSchedule is a read-only snapshot. Importing it never registers a job with its provider.
type ExternalSchedule struct {
	Task ScheduledTask
	Runs []ScheduledRun
}

type ScheduleSources struct {
	claudeHome, desktop, codexHome string
	claudeFiles                    map[string]claudeRunCache
	codexFiles                     map[string]codexHeartbeatFile
}

func LocalScheduleSources() *ScheduleSources {
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	dir := func(env, fallback string) string {
		if d := os.Getenv(env); d != "" {
			return d
		}
		if home != "" {
			return filepath.Join(home, fallback)
		}
		return ""
	}
	desktop := ""
	if configDir != "" {
		desktop = filepath.Join(configDir, "Claude")
	}
	return &ScheduleSources{
		claudeHome: dir("CLAUDE_CONFIG_DIR", ".claude"), desktop: desktop,
		codexHome: dir("CODEX_HOME", ".codex"),
	}
}

// Only the relative provider pattern is a glob. The user's home is a literal
// directory, including when its name contains brackets or other metacharacters.
func sourceMatches(base, pattern string) ([]string, error) {
	if base == "" {
		return nil, nil
	}
	paths, err := fs.Glob(os.DirFS(base), pattern)
	for i, p := range paths {
		paths[i] = filepath.Join(base, filepath.FromSlash(p))
	}
	return paths, err
}

// Scan runs on one background worker per window. Disabled sources are never opened.
func (s *ScheduleSources) Scan(ctx context.Context, claude, codex bool) ([]ExternalSchedule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var items []ExternalSchedule
	var errs []error
	if claude && ctx.Err() == nil {
		found, err := s.scanClaude(ctx)
		items = append(items, found...)
		if err != nil {
			errs = append(errs, fmt.Errorf("Claude: %w", err))
		}
	}
	if codex && ctx.Err() == nil {
		if s.codexFiles == nil {
			s.codexFiles = make(map[string]codexHeartbeatFile)
		}
		found, err := scanCodexSchedules(ctx, s.codexHome, s.codexFiles)
		items = append(items, found...)
		if err != nil {
			errs = append(errs, fmt.Errorf("Codex: %w", err))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i].Task, items[j].Task
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ExternalID < b.ExternalID
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return items, errors.Join(errs...)
}

// Transcript locates a provider transcript by exact session ID, including archived Codex sessions.
func (s *ScheduleSources) Transcript(ctx context.Context, run ScheduledRun) (ExternalSession, error) {
	if err := ctx.Err(); err != nil {
		return ExternalSession{}, err
	}
	id := run.TranscriptID
	if id == "" || filepath.Base(id) != id || strings.ContainsAny(id, "/\\*?[]") {
		return ExternalSession{}, scheduleErrorf("no local transcript for this run", "这次执行没有本地对话记录")
	}
	var path string
	switch run.Source {
	case ExternalSourceClaude:
		matches, _ := sourceMatches(s.claudeHome, "projects/*/"+id+".jsonl")
		if len(matches) > 0 {
			path = matches[0]
		}
	case ExternalSourceCodex:
		if s.codexHome == "" {
			break
		}
		for _, dir := range []string{"sessions", "archived_sessions"} {
			err := filepath.WalkDir(filepath.Join(s.codexHome, dir), func(p string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err == nil && d.Type().IsRegular() && (d.Name() == id+".jsonl" || strings.HasSuffix(d.Name(), "-"+id+".jsonl")) {
					path = p
					return fs.SkipAll
				}
				return nil
			})
			if err != nil {
				return ExternalSession{}, err
			}
			if path != "" {
				break
			}
		}
	}
	if path == "" {
		return ExternalSession{}, scheduleErrorf("the provider has no local transcript for this run", "来源应用未提供这次执行的本地对话记录")
	}
	return ExternalSession{Source: run.Source, ExternalID: id, FilePath: path, Title: run.TaskName, CreatedAt: run.StartedAt, UpdatedAt: run.FinishedAt}, nil
}
