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
		return filepath.Join(home, fallback)
	}
	return &ScheduleSources{
		claudeHome: dir("CLAUDE_CONFIG_DIR", ".claude"), desktop: filepath.Join(configDir, "Claude"),
		codexHome: dir("CODEX_HOME", ".codex"),
	}
}

// Scan runs on one background worker per window. Disabled sources are never opened.
func (s *ScheduleSources) Scan(ctx context.Context, claude, codex bool) ([]ExternalSchedule, error) {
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
	return items, errors.Join(errs...)
}

// Transcript locates a provider transcript by exact session ID, including archived Codex sessions.
func (s *ScheduleSources) Transcript(ctx context.Context, run ScheduledRun) (ExternalSession, error) {
	id := run.TranscriptID
	if id == "" || filepath.Base(id) != id || strings.ContainsAny(id, "/\\*?[]") {
		return ExternalSession{}, errors.New("no local transcript for this run")
	}
	var path string
	switch run.Source {
	case ExternalSourceClaude:
		matches, _ := filepath.Glob(filepath.Join(s.claudeHome, "projects", "*", id+".jsonl"))
		if len(matches) > 0 {
			path = matches[0]
		}
	case ExternalSourceCodex:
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
		return ExternalSession{}, errors.New("the provider has no local transcript for this run")
	}
	return ExternalSession{Source: run.Source, ExternalID: id, FilePath: path, Title: run.TaskName, CreatedAt: run.StartedAt, UpdatedAt: run.FinishedAt}, nil
}
