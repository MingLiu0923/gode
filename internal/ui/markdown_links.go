package ui

import (
	"strings"
	"time"
)

const (
	markdownLinkLimit  = 2048
	markdownLinkTTL    = 5 * time.Second
	markdownLinkChecks = 8
)

// One preview owns this cache on the UI thread. Only link decoration is
// cached: handleMarkdownLink still resolves the actual destination on click.
type markdownLinkCache struct {
	baseDir      string
	pathsVersion uint64
	rootsSig     uint64
	entries      map[string]int
	slots        []markdownLinkEntry
	next         int
}

type markdownLinkEntry struct {
	path    string
	found   bool
	checked time.Time
}

func (a *App) markdownCodeLink(cache *markdownLinkCache, baseDir string) func(string) (string, bool) {
	var rootsSig uint64
	if a.eng != nil {
		rootsSig = computeRootsSig(a.eng.WorkspaceRoots())
	}
	if cache.baseDir != baseDir || cache.pathsVersion != a.filePathsVersion || cache.rootsSig != rootsSig {
		*cache = markdownLinkCache{baseDir: baseDir, pathsVersion: a.filePathsVersion, rootsSig: rootsSig}
	}
	return cache.codeLink(time.Now(), a.resolveMarkdownTarget)
}

// MyGo asks again for every inline code span on each build. Share one clock
// reading and a bounded recheck budget across the body and all comments.
func (c *markdownLinkCache) codeLink(now time.Time, resolve func(string, string) string) func(string) (string, bool) {
	rechecks, replacements := markdownLinkChecks, markdownLinkChecks
	available := func(path string) bool {
		if i, ok := c.entries[path]; ok {
			// Files outside the workspace or omitted by the scanner can
			// change without a notification. Stagger their rechecks.
			entry := &c.slots[i]
			if rechecks > 0 && now.Sub(entry.checked) >= markdownLinkTTL {
				rechecks--
				entry.found = resolve(c.baseDir, path) != ""
				entry.checked = now
			}
			return entry.found
		}

		found := resolve(c.baseDir, path) != ""
		i := len(c.slots)
		if i == markdownLinkLimit {
			// A sequential scan just over capacity would otherwise evict
			// every key immediately before it is used on the next frame.
			if replacements == 0 {
				return found
			}
			replacements--
			i = c.next
			c.next = (c.next + 1) % markdownLinkLimit
			delete(c.entries, c.slots[i].path)
		} else {
			c.slots = append(c.slots, markdownLinkEntry{})
		}
		if c.entries == nil {
			c.entries = make(map[string]int)
		}
		// Avoid retaining the source buffer through a path substring.
		path = strings.Clone(path)
		c.slots[i] = markdownLinkEntry{path: path, found: found, checked: now}
		c.entries[path] = i
		return found
	}
	return func(code string) (string, bool) {
		cand := strings.TrimSpace(code)
		if cand == "" || strings.ContainsAny(cand, " \t\n") || !strings.ContainsAny(cand, "./:") {
			return "", false
		}
		path, _, _ := parseLocalFileLink(cand)
		if path != "" && available(path) {
			return cand, true
		}
		return "", false
	}
}
