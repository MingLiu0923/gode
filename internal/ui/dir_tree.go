package ui

import (
	"path/filepath"
	"sort"
	"strings"
)

// dirTreeNode represents a directory node in an IDEA-style compacted directory tree
// ("Group by Directory" + "Compact Middle Packages").
type dirTreeNode[T any] struct {
	Name     string // Compacted display name (e.g. ".agents/rules" or "app/dao")
	FullPath string // Canonical slash-separated directory path
	Dirs     []*dirTreeNode[T]
	Items    []T
	Total    int // Total leaf items in this subtree
}

// buildCompactDirTree groups items by their relative directory path into a sorted,
// middle-compacted directory tree. Root-level files (dir == "" or ".") remain on
// root.Items. When preserveItemOrder is false, items within each directory are
// sorted case-insensitively by filename.
func buildCompactDirTree[T any](items []T, relPathFn func(T) string, preserveItemOrder bool) *dirTreeNode[T] {
	root := &dirTreeNode[T]{}
	childIndex := map[*dirTreeNode[T]]map[string]*dirTreeNode[T]{}

	getChild := func(parent *dirTreeNode[T], seg, full string) *dirTreeNode[T] {
		m := childIndex[parent]
		if m == nil {
			m = make(map[string]*dirTreeNode[T], 4)
			childIndex[parent] = m
		}
		if existing, ok := m[seg]; ok {
			return existing
		}
		node := &dirTreeNode[T]{
			Name:     seg,
			FullPath: full,
		}
		m[seg] = node
		parent.Dirs = append(parent.Dirs, node)
		return node
	}

	for _, it := range items {
		rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPathFn(it))), "./")
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." || dir == "/" || dir == "" {
			root.Items = append(root.Items, it)
			continue
		}
		cur := root
		var acc strings.Builder
		for _, seg := range strings.Split(dir, "/") {
			if seg == "" || seg == "." {
				continue
			}
			if acc.Len() > 0 {
				acc.WriteByte('/')
			}
			acc.WriteString(seg)
			cur = getChild(cur, seg, acc.String())
		}
		cur.Items = append(cur.Items, it)
	}

	var finalize func(n *dirTreeNode[T], isRoot bool) int
	finalize = func(n *dirTreeNode[T], isRoot bool) int {
		sort.SliceStable(n.Dirs, func(i, j int) bool {
			ai := strings.ToLower(n.Dirs[i].Name)
			aj := strings.ToLower(n.Dirs[j].Name)
			if ai != aj {
				return ai < aj
			}
			return n.Dirs[i].Name < n.Dirs[j].Name
		})
		if !preserveItemOrder && len(n.Items) > 1 {
			sort.SliceStable(n.Items, func(i, j int) bool {
				bi := strings.ToLower(filepath.Base(filepath.ToSlash(relPathFn(n.Items[i]))))
				bj := strings.ToLower(filepath.Base(filepath.ToSlash(relPathFn(n.Items[j]))))
				if bi != bj {
					return bi < bj
				}
				return relPathFn(n.Items[i]) < relPathFn(n.Items[j])
			})
		}

		// Compact single-child intermediate directories (IDEA "Compact Middle Packages").
		for i, ch := range n.Dirs {
			for len(ch.Items) == 0 && len(ch.Dirs) == 1 {
				next := ch.Dirs[0]
				next.Name = ch.Name + "/" + next.Name
				ch = next
			}
			n.Dirs[i] = ch
		}

		total := len(n.Items)
		for _, ch := range n.Dirs {
			total += finalize(ch, false)
		}
		n.Total = total
		_ = isRoot
		return total
	}
	finalize(root, true)
	return root
}

// collectDirTreeItems appends every leaf item in node's subtree to out.
func collectDirTreeItems[T any](node *dirTreeNode[T], out []T) []T {
	if node == nil {
		return out
	}
	for _, d := range node.Dirs {
		out = collectDirTreeItems(d, out)
	}
	out = append(out, node.Items...)
	return out
}

// collectDirTreePaths appends every non-empty directory FullPath in node's subtree.
func collectDirTreePaths[T any](node *dirTreeNode[T], out []string) []string {
	if node == nil {
		return out
	}
	if node.FullPath != "" {
		out = append(out, node.FullPath)
	}
	for _, d := range node.Dirs {
		out = collectDirTreePaths(d, out)
	}
	return out
}
