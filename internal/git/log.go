package git

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	graphPaletteSize = 8
	gitLogFormat     = "--format=%h%x1f%H%x1f%P%x1f%D%x1f%an%x1f%ae%x1f%cr%x1f%aI%x1f%s%x1f%b%x1e"
)

// RefDecoration represents one structured ref badge on a commit (HEAD, local, remote, tag).
type RefDecoration struct {
	Name   string // e.g. "main", "origin/main", "v1.0.0", "HEAD"
	Kind   string // "head", "local", "remote", "tag"
	IsHead bool   // true when HEAD directly points to this ref
}

// GraphLane represents a vertical pass-through lane passing through a commit row.
type GraphLane struct {
	Col   int
	Color int
}

// GraphEdge represents a directed connector on a commit row.
// For IncomingEdges: connects (FromCol, top) -> (ToCol, center).
// For OutgoingEdges: connects (FromCol, center) -> (ToCol, bottom).
type GraphEdge struct {
	FromCol int
	ToCol   int
	Color   int
	IsMerge bool
}

// GraphRow holds the complete multi-lane commit graph layout for a single row.
type GraphRow struct {
	Column        int
	Color         int
	ActiveLanes   []GraphLane
	IncomingEdges []GraphEdge
	OutgoingEdges []GraphEdge
	LaneCount     int
	MaxLanes      int
}

// Commit describes one entry in the Git Log Commit Graph.
type Commit struct {
	SHA          string
	FullSHA      string
	Parents      []string
	Children     []string        // Reverse child SHAs computed across the fetched commit set
	Refs         []string        // Human-readable ref labels (backward-compatible)
	Decorations  []RefDecoration // Structured ref badges ("head", "local", "remote", "tag")
	Subject      string
	Body         string // Full commit body beyond subject
	Author       string
	AuthorEmail  string
	TimeAgo      string
	DateISO      string // Author ISO-8601 timestamp
	Lane         int    // Visual lane column index (matches Graph.Column)
	Graph        GraphRow
	InHead       bool   // reachable from current HEAD
	CherryPicked bool   // patch-equivalent commit exists in current HEAD (git cherry '-')
	Incoming     bool   // in HEAD..@{u} (remote update not yet pulled)
	Outgoing     bool   // in @{u}..HEAD (local commit not yet pushed)
	CherryState  string // "", "<", ">", "=" in Branch Compare mode
}

// IsMergedIntoHead reports whether this commit's changes are already present in
// the current HEAD branch (either by direct ancestry or cherry-pick patch equivalence).
func (c Commit) IsMergedIntoHead() bool {
	return c.InHead || c.CherryPicked || c.CherryState == "=" || c.CherryState == "<"
}

// LogFilter configures rich commit log querying for LogFiltered.
type LogFilter struct {
	Query     string   // Substring match against commit message or commit SHA prefix
	Branch    string   // "", "ALL" = all refs; "--branches", "--remotes", "--tags", or specific branch/ref
	ExtraRefs []string // Additional refs to include alongside a specific Branch ref
	Author    string   // Substring match against author name or email
	Since     string   // Relative or ISO date (e.g. "24 hours ago", "7 days ago", "30 days ago")
	Path      string   // Relative file or directory path filter
	Limit     int      // Maximum number of commits (defaults to 60 if <= 0)
}

// CommitFile describes one changed file in a commit detail card.
type CommitFile struct {
	RelPath string
	OldPath string // Non-empty for renamed/copied files
	Status  string // "M", "A", "D", "R", "C"
	Added   int
	Deleted int
	Binary  bool
}

// Log fetches commits (optionally scoped to branchFilter and search query) and
// assigns multi-lane commit graph geometry.
func (r *Repo) Log(ctx context.Context, limit int, branchFilter, query string) []Commit {
	return r.LogFiltered(ctx, LogFilter{
		Limit:  limit,
		Branch: branchFilter,
		Query:  query,
	})
}

// LogFiltered fetches commits matching filter, populates rich metadata (AuthorEmail,
// Body, Decorations, Children), and computes multi-lane parallel commit graph rows.
func (r *Repo) LogFiltered(ctx context.Context, filter LogFilter) []Commit {
	return r.logInternal(ctx, filter, false)
}

// FileHistory fetches the commit history for a specific file (following renames via --follow).
func (r *Repo) FileHistory(ctx context.Context, relPath string, limit int) []Commit {
	p := filepath.ToSlash(strings.TrimSpace(relPath))
	if p == "" {
		return nil
	}
	commits := r.logInternal(ctx, LogFilter{
		Branch: "HEAD",
		Path:   p,
		Limit:  limit,
	}, true)
	if len(commits) == 0 {
		// Fallback without --follow (e.g. if relPath is a directory).
		commits = r.logInternal(ctx, LogFilter{
			Branch: "HEAD",
			Path:   p,
			Limit:  limit,
		}, false)
	}
	return commits
}

// DistinctAuthors returns distinct author names from repository history (ordered by recency).
func (r *Repo) DistinctAuthors(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	scanLimit := limit * 20
	if scanLimit < 2000 {
		scanLimit = 2000
	}
	out, err := r.run(ctx, "log", "--branches", "--remotes", "--tags", "HEAD", "-n", strconv.Itoa(scanLimit), "--format=%an")
	if err != nil {
		// Unborn repository with no commits yet is not an error for an author filter dropdown.
		msg := err.Error()
		if strings.Contains(msg, "does not have any commits") || strings.Contains(msg, "ambiguous argument 'HEAD'") {
			return nil, nil
		}
		return nil, err
	}
	seen := make(map[string]struct{}, limit)
	var authors []string
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		authors = append(authors, name)
		if len(authors) >= limit {
			break
		}
	}
	return authors, nil
}

func (r *Repo) logInternal(ctx context.Context, filter LogFilter, follow bool) []Commit {
	limit := filter.Limit
	if limit <= 0 {
		limit = 60
	}

	args := []string{
		"-c", "core.quotepath=false",
		"log",
		"-n", strconv.Itoa(limit),
		"--decorate=full",
		gitLogFormat,
	}
	if follow {
		args = append(args, "--follow")
	}

	bf := strings.TrimSpace(filter.Branch)
	hasExtraRefs := false
	switch bf {
	case "", "ALL":
		// Match IntelliJ IDEA's "All": include local branches, remote branches, tags, and HEAD
		// (for detached HEAD), while excluding internal custom refs such as refs/stash,
		// refs/notes/*, refs/original/*, or refs/agent-desk/checkpoints/*.
		args = append(args, "--branches", "--remotes", "--tags", "HEAD")
	default:
		args = append(args, bf)
		for _, extraRef := range filter.ExtraRefs {
			if er := strings.TrimSpace(extraRef); er != "" {
				args = append(args, er)
				hasExtraRefs = true
			}
		}
	}

	hasIgnoreCase := false
	if a := strings.TrimSpace(filter.Author); a != "" {
		args = append(args, "--author="+a)
		hasIgnoreCase = true
	}
	if s := strings.TrimSpace(filter.Since); s != "" {
		args = append(args, "--since="+s)
	}
	q := strings.TrimSpace(filter.Query)
	if q != "" {
		args = append(args, "--grep="+q)
		hasIgnoreCase = true
	}
	if hasIgnoreCase {
		args = append(args, "-i")
	}
	// Path filters come from exact file/dir picks (not typed patterns), so match
	// them literally; a directory still matches everything below it.
	if p := filepath.ToSlash(strings.TrimSpace(filter.Path)); p != "" {
		args = append(args, "--", literalPathspec(p))
	}

	var commits []Commit
	if out, err := r.run(ctx, args...); err == nil {
		commits = parseGitLogRecords(out)
	} else if (bf == "" || bf == "ALL") && strings.Contains(err.Error(), "ambiguous argument 'HEAD'") {
		// On an orphan/unborn HEAD where other branches exist, fall back to branches/remotes/tags without HEAD.
		var fallbackArgs []string
		for _, a := range args {
			if a != "HEAD" {
				fallbackArgs = append(fallbackArgs, a)
			}
		}
		if out2, err2 := r.run(ctx, fallbackArgs...); err2 == nil {
			commits = parseGitLogRecords(out2)
		}
	}

	// If Query looks like a commit SHA prefix, also resolve that SHA directly so
	// searching by hash works seamlessly alongside message search.
	if q != "" && len(q) >= 4 && len(q) <= 64 && isHex(q) {
		if shaOut, err := r.run(ctx, "rev-parse", "--verify", "--quiet", q+"^{commit}"); err == nil {
			resolved := strings.TrimSpace(shaOut)
			already := false
			for _, c := range commits {
				if c.FullSHA == resolved {
					already = true
					break
				}
			}
			if !already && resolved != "" {
				shaArgs := []string{
					"-c", "core.quotepath=false",
					"log", "-n", "1",
					"--decorate=full",
					gitLogFormat,
				}
				if a := strings.TrimSpace(filter.Author); a != "" {
					shaArgs = append(shaArgs, "--author="+a, "-i")
				}
				if s := strings.TrimSpace(filter.Since); s != "" {
					shaArgs = append(shaArgs, "--since="+s)
				}
				shaArgs = append(shaArgs, resolved)
				if p := filepath.ToSlash(strings.TrimSpace(filter.Path)); p != "" {
					shaArgs = append(shaArgs, "--", literalPathspec(p))
				}
				if oneOut, err := r.run(ctx, shaArgs...); err == nil {
					extra := parseGitLogRecords(oneOut)
					if len(extra) > 0 {
						commits = append(extra, commits...)
						if len(commits) > limit {
							commits = commits[:limit]
						}
					}
				}
			}
		}
	}

	if len(commits) == 0 {
		return nil
	}

	populateCommitChildren(commits)
	rows := ComputeCommitGraph(commits)
	for i := range commits {
		commits[i].Graph = rows[i]
		commits[i].Lane = rows[i].Column
	}
	r.annotateCommitStatus(ctx, commits, bf, hasExtraRefs)
	return commits
}

func parseGitLogRecords(out string) []Commit {
	records := strings.Split(out, "\x1e")
	commits := make([]Commit, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimLeft(rec, "\r\n")
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 10)
		if len(parts) < 10 {
			continue
		}
		var parents []string
		if pStr := strings.TrimSpace(parts[2]); pStr != "" {
			parents = strings.Fields(pStr)
		}
		refs, decs := parseDecorations(parts[3])
		commits = append(commits, Commit{
			SHA:         strings.TrimSpace(parts[0]),
			FullSHA:     strings.TrimSpace(parts[1]),
			Parents:     parents,
			Refs:        refs,
			Decorations: decs,
			Author:      parts[4],
			AuthorEmail: parts[5],
			TimeAgo:     shortenRelTime(parts[6]),
			DateISO:     strings.TrimSpace(parts[7]),
			Subject:     strings.TrimRight(parts[8], "\r\n"),
			Body:        strings.TrimSpace(parts[9]),
		})
	}
	return commits
}

func parseDecorations(raw string) ([]string, []RefDecoration) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var refs []string
	var decs []RefDecoration
	for _, tok := range strings.Split(raw, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		switch {
		case tok == "HEAD":
			refs = append(refs, "HEAD")
			decs = append(decs, RefDecoration{Name: "HEAD", Kind: "head", IsHead: true})
		case strings.HasPrefix(tok, "HEAD -> "):
			target := strings.TrimPrefix(tok, "HEAD -> ")
			name := strings.TrimPrefix(target, "refs/heads/")
			refs = append(refs, "HEAD -> "+name)
			decs = append(decs, RefDecoration{Name: name, Kind: "head", IsHead: true})
		case strings.HasPrefix(tok, "tag: "):
			target := strings.TrimPrefix(tok, "tag: ")
			name := strings.TrimPrefix(target, "refs/tags/")
			refs = append(refs, "tag: "+name)
			decs = append(decs, RefDecoration{Name: name, Kind: "tag"})
		case strings.HasPrefix(tok, "refs/heads/"):
			name := strings.TrimPrefix(tok, "refs/heads/")
			refs = append(refs, name)
			decs = append(decs, RefDecoration{Name: name, Kind: "local"})
		case strings.HasPrefix(tok, "refs/remotes/"):
			name := strings.TrimPrefix(tok, "refs/remotes/")
			refs = append(refs, name)
			if !strings.HasSuffix(name, "/HEAD") {
				decs = append(decs, RefDecoration{Name: name, Kind: "remote"})
			}
		case strings.HasPrefix(tok, "refs/tags/"):
			name := strings.TrimPrefix(tok, "refs/tags/")
			refs = append(refs, "tag: "+name)
			decs = append(decs, RefDecoration{Name: name, Kind: "tag"})
		case strings.HasPrefix(tok, "refs/"):
			// Ignore non-branch internal namespaces (e.g. refs/stash, refs/notes/*, refs/agent-desk/*).
			continue
		default:
			refs = append(refs, tok)
			decs = append(decs, RefDecoration{Name: tok, Kind: "local"})
		}
	}
	return refs, decs
}

func populateCommitChildren(commits []Commit) {
	idxBySHA := make(map[string]int, len(commits))
	for i, c := range commits {
		if c.FullSHA != "" {
			idxBySHA[c.FullSHA] = i
		}
	}
	for _, c := range commits {
		if c.FullSHA == "" {
			continue
		}
		for _, p := range c.Parents {
			if pIdx, ok := idxBySHA[p]; ok {
				commits[pIdx].Children = append(commits[pIdx].Children, c.FullSHA)
			}
		}
	}
}

// ComputeCommitGraph computes true multi-lane parallel parent-tracking graph rows
// for a topologically ordered commit slice (each commit appears before its parents).
// Every row's bottom column endpoints match the next row's top column endpoints.
func ComputeCommitGraph(commits []Commit) []GraphRow {
	if len(commits) == 0 {
		return nil
	}

	type laneSlot struct {
		sha   string
		color int
	}

	var slots []laneSlot
	nextColor := 0
	rows := make([]GraphRow, len(commits))
	globalMaxLanes := 1

	findSlot := func(sha string) int {
		for i, sl := range slots {
			if sl.sha == sha {
				return i
			}
		}
		return -1
	}
	allocSlot := func() int {
		for i, sl := range slots {
			if sl.sha == "" {
				return i
			}
		}
		slots = append(slots, laneSlot{})
		return len(slots) - 1
	}

	for rowIdx, c := range commits {
		key := c.FullSHA
		if key == "" {
			key = c.SHA
		}

		// Find all lanes currently expecting this commit.
		var matches []int
		for i, sl := range slots {
			if sl.sha != "" && sl.sha == key {
				matches = append(matches, i)
			}
		}

		var (
			col      int
			color    int
			incoming []GraphEdge
			active   []GraphLane
		)

		if len(matches) > 0 {
			col = matches[0]
			color = slots[col].color
			for mi, mIdx := range matches {
				incoming = append(incoming, GraphEdge{
					FromCol: mIdx,
					ToCol:   col,
					Color:   slots[mIdx].color,
					IsMerge: mi > 0,
				})
			}
			for i, sl := range slots {
				if sl.sha != "" && sl.sha != key {
					active = append(active, GraphLane{Col: i, Color: sl.color})
				}
			}
			for _, mIdx := range matches {
				slots[mIdx] = laneSlot{}
			}
		} else {
			for i, sl := range slots {
				if sl.sha != "" {
					active = append(active, GraphLane{Col: i, Color: sl.color})
				}
			}
			col = allocSlot()
			color = nextColor % graphPaletteSize
			nextColor++
		}

		// Deduplicate parents defensively and skip empty/self-references.
		var parents []string
		for _, p := range c.Parents {
			if p == "" || p == key {
				continue
			}
			dup := false
			for _, existing := range parents {
				if existing == p {
					dup = true
					break
				}
			}
			if !dup {
				parents = append(parents, p)
			}
		}

		var outgoing []GraphEdge
		if len(parents) > 0 {
			// First parent stays straight in col unless already tracked further left,
			// keeping primary branch lineages aligned to the left.
			p0 := parents[0]
			existing0 := findSlot(p0)
			if existing0 >= 0 && existing0 < col {
				outgoing = append(outgoing, GraphEdge{
					FromCol: col,
					ToCol:   existing0,
					Color:   color,
					IsMerge: true,
				})
			} else {
				slots[col] = laneSlot{sha: p0, color: color}
				outgoing = append(outgoing, GraphEdge{
					FromCol: col,
					ToCol:   col,
					Color:   color,
					IsMerge: false,
				})
			}

			// Additional parents (merge / octopus commits) connect to an existing lane
			// or branch out into a new lane slot with a distinct palette color.
			for _, p := range parents[1:] {
				existing := findSlot(p)
				if existing >= 0 {
					outgoing = append(outgoing, GraphEdge{
						FromCol: col,
						ToCol:   existing,
						Color:   slots[existing].color,
						IsMerge: true,
					})
				} else {
					newCol := allocSlot()
					newColor := nextColor % graphPaletteSize
					nextColor++
					slots[newCol] = laneSlot{sha: p, color: newColor}
					outgoing = append(outgoing, GraphEdge{
						FromCol: col,
						ToCol:   newCol,
						Color:   newColor,
						IsMerge: true,
					})
				}
			}
		}

		// Trim trailing empty slots so active width shrinks once side branches end.
		for len(slots) > 0 && slots[len(slots)-1].sha == "" {
			slots = slots[:len(slots)-1]
		}

		maxCol := col
		for _, l := range active {
			if l.Col > maxCol {
				maxCol = l.Col
			}
		}
		for _, e := range incoming {
			if e.FromCol > maxCol {
				maxCol = e.FromCol
			}
			if e.ToCol > maxCol {
				maxCol = e.ToCol
			}
		}
		for _, e := range outgoing {
			if e.FromCol > maxCol {
				maxCol = e.FromCol
			}
			if e.ToCol > maxCol {
				maxCol = e.ToCol
			}
		}
		laneCount := maxCol + 1
		if laneCount > globalMaxLanes {
			globalMaxLanes = laneCount
		}

		rows[rowIdx] = GraphRow{
			Column:        col,
			Color:         color,
			ActiveLanes:   active,
			IncomingEdges: incoming,
			OutgoingEdges: outgoing,
			LaneCount:     laneCount,
		}
	}

	for i := range rows {
		rows[i].MaxLanes = globalMaxLanes
	}
	return rows
}

// CommitFiles returns the changed files and +/- stats for a commit SHA.
// Uses -z NUL-delimited output with -M rename detection so renamed files,
// paths containing spaces/quotes/non-ASCII, root commits, and merge commits
// are all reported accurately.
func (r *Repo) CommitFiles(ctx context.Context, sha string) []CommitFile {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return nil
	}
	type nameStatusEntry struct {
		status  string
		oldPath string
	}
	statusMap := map[string]nameStatusEntry{}
	var statusOrder []string
	if out, err := r.run(ctx, "-c", "core.quotepath=false", "show", "-m", "--first-parent", "-M", "--name-status", "-z", "--format=", sha); err == nil && out != "" {
		tokens := strings.Split(out, "\x00")
		for i := 0; i < len(tokens); {
			tok := strings.TrimLeft(tokens[i], "\r\n")
			if tok == "" {
				i++
				continue
			}
			code := tok[:1]
			if (code == "R" || code == "C") && i+2 < len(tokens) {
				oldP := filepath.ToSlash(tokens[i+1])
				newP := filepath.ToSlash(tokens[i+2])
				if newP != "" {
					if _, exists := statusMap[newP]; !exists {
						statusOrder = append(statusOrder, newP)
					}
					statusMap[newP] = nameStatusEntry{status: code, oldPath: oldP}
				}
				i += 3
				continue
			}
			if i+1 < len(tokens) {
				p := filepath.ToSlash(tokens[i+1])
				if p != "" {
					if _, exists := statusMap[p]; !exists {
						statusOrder = append(statusOrder, p)
					}
					statusMap[p] = nameStatusEntry{status: code}
				}
				i += 2
				continue
			}
			i++
		}
	}

	out, err := r.run(ctx, "-c", "core.quotepath=false", "show", "-m", "--first-parent", "-M", "--numstat", "-z", "--format=", sha)
	if err != nil {
		if len(statusOrder) == 0 {
			return nil
		}
		files := make([]CommitFile, 0, len(statusOrder))
		for _, p := range statusOrder {
			ns := statusMap[p]
			st := ns.status
			if st == "" {
				st = "M"
			}
			files = append(files, CommitFile{RelPath: p, OldPath: ns.oldPath, Status: st})
		}
		return files
	}

	var files []CommitFile
	seen := make(map[string]bool, len(statusMap))
	tokens := strings.Split(out, "\x00")
	for i := 0; i < len(tokens); {
		tok := strings.TrimLeft(tokens[i], "\r\n")
		if tok == "" {
			i++
			continue
		}
		fields := strings.SplitN(tok, "\t", 3)
		if len(fields) < 3 {
			i++
			continue
		}
		var add, del int
		binary := fields[0] == "-" || fields[1] == "-"
		if !binary {
			add, _ = strconv.Atoi(fields[0])
			del, _ = strconv.Atoi(fields[1])
		}
		var oldP, relP string
		if fields[2] == "" {
			// Rename/copy entry in -z numstat: "<add>\t<del>\t\0<old>\0<new>\0"
			if i+2 < len(tokens) {
				oldP = filepath.ToSlash(tokens[i+1])
				relP = filepath.ToSlash(tokens[i+2])
			}
			i += 3
		} else {
			relP = filepath.ToSlash(fields[2])
			i++
		}
		if relP == "" {
			continue
		}
		ns := statusMap[relP]
		st := ns.status
		if st == "" {
			if oldP != "" && oldP != relP {
				st = "R"
			} else {
				st = "M"
			}
		}
		if oldP == "" {
			oldP = ns.oldPath
		}
		seen[relP] = true
		files = append(files, CommitFile{
			RelPath: relP,
			OldPath: oldP,
			Status:  st,
			Added:   add,
			Deleted: del,
			Binary:  binary,
		})
	}
	// Preserve any files reported by --name-status that --numstat omitted (e.g. pure mode changes).
	for _, p := range statusOrder {
		if seen[p] {
			continue
		}
		ns := statusMap[p]
		st := ns.status
		if st == "" {
			st = "M"
		}
		files = append(files, CommitFile{
			RelPath: p,
			OldPath: ns.oldPath,
			Status:  st,
		})
	}
	return files
}

// CommitParentSHA returns the full SHA of commit's first parent, or "" for a root commit.
func (r *Repo) CommitParentSHA(ctx context.Context, sha string) string {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return ""
	}
	out, err := r.run(ctx, "rev-parse", "--verify", "--quiet", sha+"^1")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
