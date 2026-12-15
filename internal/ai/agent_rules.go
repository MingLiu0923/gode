package ai

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type ruleFile struct{ label, text string }

const maxRuleFiles = 64

// LoadProjectRules reads rules in root order. It never scans skills or the
// rest of the workspace. Interactive callers also include personal rules.
func LoadProjectRules(roots []string) (string, []string) {
	return loadRules(roots, false, projectRuleRelPaths)
}

// ChatRuleFiles lists the rules that are included on an interactive turn.
func ChatRuleFiles(roots []string) []string {
	_, names := loadRules(roots, true, projectRuleRelPaths)
	return names
}

func loadRules(roots []string, personal bool, baseRules []string) (string, []string) {
	if len(roots) == 0 {
		return "", nil
	}
	seen := make(map[string]bool)
	var files []ruleFile
	scan := func(base, label string, home bool) {
		if strings.TrimSpace(base) == "" || len(files) >= maxRuleFiles {
			return
		}
		root, err := os.OpenRoot(base)
		if err != nil {
			return
		}
		defer root.Close()
		add := func(rel string) {
			if len(files) >= maxRuleFiles {
				return
			}
			rel = filepath.FromSlash(rel)
			info, err := root.Lstat(rel)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return
			}
			key := canonicalRealPath(filepath.Join(base, rel))
			if seen[key] {
				return
			}
			text, err := readSlashFile(root, rel, maxSingleRuleBytes+4)
			if err != nil {
				return
			}
			text = strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
			if text == "" {
				return
			}
			seen[key] = true
			files = append(files, ruleFile{label + filepath.ToSlash(rel), text})
		}
		if !home {
			for _, rel := range baseRules {
				add(rel)
			}
		}
		for _, dir := range []string{".agents", ".agent"} {
			if !agentDirectory(root, dir) {
				continue
			}
			for _, leaf := range []string{"rules", "rule"} {
				prefix := dir + "/" + leaf
				for _, ext := range []string{".md", ".mdc", ".txt"} {
					add(prefix + ext)
				}
				_ = fs.WalkDir(root.FS(), prefix, func(path string, e fs.DirEntry, err error) error {
					if err != nil {
						return nil
					}
					if len(files) >= maxRuleFiles {
						return fs.SkipAll
					}
					if e.IsDir() {
						if strings.HasPrefix(e.Name(), ".") || strings.Count(path, "/") > 8 {
							return fs.SkipDir
						}
						return nil
					}
					if path == prefix {
						add(path)
						return nil
					}
					if strings.HasPrefix(e.Name(), ".") {
						return nil
					}
					switch strings.ToLower(filepath.Ext(path)) {
					case ".md", ".mdc", ".txt", ".markdown":
						add(path)
					}
					return nil
				})
			}
		}
	}
	for _, root := range roots {
		prefix := ""
		if len(roots) > 1 {
			prefix = filepath.Base(filepath.Clean(root)) + "/"
		}
		scan(root, prefix, false)
	}
	if personal {
		if home, err := os.UserHomeDir(); err == nil {
			scan(home, "~/", true)
		}
	}
	return joinRuleFiles(files)
}

// Share the budget across files so two long instruction files don't starve
// the rest. Bound the entire prompt, including labels and truncation markers.
func joinRuleFiles(files []ruleFile) (string, []string) {
	const marker = "\n... [truncated]"
	// Reserve space for small rules first, then divide the remainder
	// evenly among larger ones without changing their display order.
	sizes := make([]int, len(files))
	budget := maxTotalRulesBytes
	for i, f := range files {
		budget -= len("## Project Rule ()\n\n\n") + len(f.label)
		sizes[i] = min(maxSingleRuleBytes, len(f.text))
	}
	slices.Sort(sizes)
	limit := maxSingleRuleBytes
	for i, n := range sizes {
		share := budget / (len(sizes) - i)
		if n > share {
			limit = max(len(marker)+4, share)
			break
		}
		budget -= n
	}
	var b strings.Builder
	var names []string
	for _, f := range files {
		header := fmt.Sprintf("## Project Rule (%s)\n", f.label)
		text := f.text
		if len(text) > limit {
			text = truncateUTF8Bytes(text, limit-len(marker)) + marker
		}
		if b.Len()+len(header)+len(text)+2 > maxTotalRulesBytes {
			continue
		}
		b.WriteString(header)
		b.WriteString(text)
		b.WriteString("\n\n")
		names = append(names, f.label)
	}
	return strings.TrimSpace(b.String()), names
}
