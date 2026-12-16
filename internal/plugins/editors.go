package plugins

import (
	"fmt"
	"iter"
	"strings"

	"gode/pkg/godeplugin"
)

// EditorSelection holds normalized suffix associations. Explicit may be
// "builtin" to bypass both layers of saved preferences for this open.
type EditorSelection struct {
	Explicit  string
	Workspace map[string]string
	User      map[string]string
}

// suffixes visits the longest complete suffix first. Directory names are
// never selectors and a provider matching several suffixes is listed once.
func suffixes(filename string) iter.Seq[string] {
	return func(yield func(string) bool) {
		name := strings.ToLower(filename[strings.LastIndexAny(filename, "/\\")+1:])
		for i := range name {
			if name[i] == '.' && !yield(name[i:]) {
				return
			}
		}
	}
}

// MatchEditors lists static candidates only. ActivateProvider checks the
// current instance, grants and negotiated renderer before any use.
func (r ExtensionRegistry) MatchEditors(filename string) []Registration[godeplugin.EditorContribution] {
	var out []Registration[godeplugin.EditorContribution]
	seen := make(map[int]bool)
	for suffix := range suffixes(filename) {
		for _, i := range r.bySuffix[suffix] {
			e := r.Editors.entries[i]
			if seen[i] || !r.enabled(e.PluginID) {
				continue
			}
			seen[i] = true
			e.Value = cloneContribution(e.Value)
			out = append(out, e)
		}
	}
	return out
}

// ResolveEditor never picks a plugin implicitly. A zero registration means
// use the built-in handler. A stale or mismatched choice also explains why.
func (r ExtensionRegistry) ResolveEditor(filename string, selection EditorSelection) (Registration[godeplugin.EditorContribution], error) {
	var builtin Registration[godeplugin.EditorContribution]
	id := selection.Explicit
	if id == "" {
	defaults:
		for _, layer := range []map[string]string{selection.Workspace, selection.User} {
			for suffix := range suffixes(filename) {
				if saved, ok := layer[suffix]; ok {
					id = saved
					break defaults
				}
			}
		}
	}
	if id == "" || id == "builtin" {
		return builtin, nil
	}
	for _, candidate := range r.MatchEditors(filename) {
		if candidate.QualifiedID() == id {
			return candidate, nil
		}
	}
	return builtin, fmt.Errorf("editor %q is disabled, unavailable, or does not match this file", id)
}
