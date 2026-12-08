package engine

import (
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const maxEngineLogs = 500

// LogEntry is a structured IDE/LSP/Git/Navigation log record surfaced in the
// bottom Logs / Output panel so errors are never lost after toasts dismiss.
type LogEntry struct {
	ID       uint64    `json:"id"`
	Time     time.Time `json:"time"`
	Level    string    `json:"level"` // "info", "warn", "error"
	Source   string    `json:"source"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail"`
	FilePath string    `json:"file_path,omitempty"`
	Line     int       `json:"line,omitempty"`
}

// LSPStderrEntry captures the current status and trailing stderr output of a
// language server instance for direct inspection in the Logs panel.
type LSPStderrEntry struct {
	ServerName string `json:"server_name"`
	RootDir    string `json:"root_dir"`
	Status     string `json:"status"`
	Stderr     string `json:"stderr"`
}

// Log records a structured event into the Engine's bounded log buffer.
func (e *Engine) Log(level, source, title, detail string) {
	e.LogAt(level, source, title, detail, "", 0)
}

// LogAt records a structured event optionally linked to a source file and 1-based line.
func (e *Engine) LogAt(level, source, title, detail, filePath string, line int) {
	if e == nil {
		return
	}
	lvl := strings.ToLower(strings.TrimSpace(level))
	switch lvl {
	case "error", "err":
		lvl = "error"
	case "warn", "warning":
		lvl = "warn"
	default:
		lvl = "info"
	}
	source = strings.TrimSpace(source)
	if source == "" {
		source = "IDE"
	}
	title = strings.TrimSpace(title)
	detail = strings.TrimSpace(detail)
	if title == "" && detail == "" {
		return
	}
	if filePath != "" {
		filePath = filepath.Clean(filePath)
	}

	e.logMu.Lock()
	e.logSeq++
	entry := LogEntry{
		ID:       e.logSeq,
		Time:     time.Now(),
		Level:    lvl,
		Source:   source,
		Title:    title,
		Detail:   detail,
		FilePath: filePath,
		Line:     line,
	}
	e.logs = append(e.logs, entry)
	if len(e.logs) > maxEngineLogs {
		drop := len(e.logs) - maxEngineLogs
		e.logs = append(e.logs[:0], e.logs[drop:]...)
	}
	if lvl == "error" || lvl == "warn" {
		e.unreadLogErrors++
	}
	e.logMu.Unlock()
	e.notifyChange()
}

// Logs returns a newest-first snapshot of recorded Engine/UI/LSP log entries.
func (e *Engine) Logs() []LogEntry {
	if e == nil {
		return nil
	}
	e.logMu.RLock()
	defer e.logMu.RUnlock()
	n := len(e.logs)
	if n == 0 {
		return nil
	}
	out := make([]LogEntry, n)
	for i := 0; i < n; i++ {
		out[i] = e.logs[n-1-i]
	}
	return out
}

// ClearLogs empties the recorded log buffer and resets unread error counts.
func (e *Engine) ClearLogs() {
	if e == nil {
		return
	}
	e.logMu.Lock()
	e.logs = nil
	e.unreadLogErrors = 0
	e.logMu.Unlock()
	e.notifyChange()
}

// ErrorLogCount returns (total error+warn entries, unread error+warn entries).
func (e *Engine) ErrorLogCount() (totalErrors, unreadErrors int) {
	if e == nil {
		return 0, 0
	}
	e.logMu.RLock()
	defer e.logMu.RUnlock()
	for _, entry := range e.logs {
		if entry.Level == "error" || entry.Level == "warn" {
			totalErrors++
		}
	}
	return totalErrors, e.unreadLogErrors
}

// MarkLogsRead resets the unread error/warning counter once the user opens the Logs panel.
func (e *Engine) MarkLogsRead() {
	if e == nil {
		return
	}
	e.logMu.Lock()
	changed := e.unreadLogErrors != 0
	e.unreadLogErrors = 0
	e.logMu.Unlock()
	if changed {
		e.notifyChange()
	}
}

// LSPStderrSnapshots returns status and captured stderr output for all LSP
// entries so developers can diagnose language server failures directly in-app.
func (e *Engine) LSPStderrSnapshots() []LSPStderrEntry {
	if e == nil {
		return nil
	}
	e.lspMu.RLock()
	out := make([]LSPStderrEntry, 0, len(e.lspEntries))
	for _, ent := range e.lspEntries {
		if ent == nil {
			continue
		}
		name := ent.cfg.Name
		if name == "" {
			name = ent.serverKey
		}
		stderr := ""
		if ent.client != nil {
			stderr = strings.TrimSpace(ent.client.Stderr())
		}
		out = append(out, LSPStderrEntry{
			ServerName: name,
			RootDir:    ent.rootDir,
			Status:     ent.status,
			Stderr:     stderr,
		})
	}
	e.lspMu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].ServerName != out[j].ServerName {
			return out[i].ServerName < out[j].ServerName
		}
		return out[i].RootDir < out[j].RootDir
	})
	return out
}
