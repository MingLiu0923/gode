package engine

import (
	"go/build/constraint"
	"os"
	"runtime"
	"sort"
	"strings"

	"gode/internal/lsp"
)

// extractDocBuildTags inspects the build-constraint header of a Go document
// (//go:build or // +build) and returns the minimal sorted list of custom
// build tags required to satisfy the constraint when the file is excluded
// under the host's default build context (e.g. ["wireinject"] for Google Wire
// injector files). Returns nil for normal files or files already included.
func extractDocBuildTags(doc *Document) []string {
	if doc == nil || doc.LanguageID != "go" || doc.Buffer == nil {
		return nil
	}
	// Build constraints must appear before the package clause; inspect only
	// the leading portion of the buffer to stay O(1) even on large files.
	maxLines := min(doc.Buffer.LineCount(), 64)
	var b strings.Builder
	for i := 0; i < maxLines; i++ {
		line := doc.Buffer.Line(i)
		b.WriteString(line)
		b.WriteByte('\n')
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "package ") {
			break
		}
	}
	return extractGoBuildTags(b.String())
}

// extractGoBuildTags parses //go:build or // +build constraints from Go source
// header lines and returns custom positive build tags needed when the default
// host build context excludes the file.
func extractGoBuildTags(src string) []string {
	expr := parseGoBuildConstraint(src)
	if expr == nil {
		return nil
	}
	// If already satisfied under default host tags, no extra -tags flag is needed.
	if expr.Eval(isDefaultHostTag) {
		return nil
	}
	tags, ok := minimalCustomTagsForExpr(expr)
	if !ok || len(tags) == 0 {
		return nil
	}
	tagSet := make(map[string]bool, len(tags))
	for _, t := range tags {
		tagSet[t] = true
	}
	// Double-check that adding these tags actually satisfies the constraint.
	if !expr.Eval(func(tag string) bool { return isDefaultHostTag(tag) || tagSet[tag] }) {
		return nil
	}
	sort.Strings(tags)
	return tags
}

// parseGoBuildConstraint follows Go's build-tag precedence: a //go:build line
// takes precedence over legacy // +build lines, and all constraints must appear
// before the package clause.
func parseGoBuildConstraint(src string) constraint.Expr {
	var goBuild constraint.Expr
	var plusBuilds []constraint.Expr

	inBlockComment := false
	for _, rawLine := range strings.Split(src, "\n") {
		line := strings.TrimSpace(rawLine)
		if inBlockComment {
			if idx := strings.Index(line, "*/"); idx >= 0 {
				inBlockComment = false
			}
			continue
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/*") {
			if !strings.Contains(line, "*/") {
				inBlockComment = true
			}
			continue
		}
		if strings.HasPrefix(line, "//") {
			if constraint.IsGoBuild(line) {
				if e, err := constraint.Parse(line); err == nil {
					goBuild = e
				}
			} else if constraint.IsPlusBuild(line) {
				if e, err := constraint.Parse(line); err == nil {
					plusBuilds = append(plusBuilds, e)
				}
			}
			continue
		}
		// Reached non-comment code (typically `package ...`).
		break
	}
	if goBuild != nil {
		return goBuild
	}
	if len(plusBuilds) == 0 {
		return nil
	}
	combined := plusBuilds[0]
	for _, next := range plusBuilds[1:] {
		combined = &constraint.AndExpr{X: combined, Y: next}
	}
	return combined
}

func isDefaultHostTag(tag string) bool {
	if tag == runtime.GOOS || tag == runtime.GOARCH || tag == "cgo" || tag == "gc" {
		return true
	}
	if tag == "unix" {
		switch runtime.GOOS {
		case "darwin", "linux", "freebsd", "openbsd", "netbsd", "dragonfly", "solaris", "aix", "android", "illumos", "ios":
			return true
		}
	}
	if strings.HasPrefix(tag, "go1.") {
		return true
	}
	return false
}

// isForeignPlatformOrSpecialTag filters out tags that should not be passed as
// custom `-tags=...` flags (foreign GOOS/GOARCH targets, `ignore`, Go versions).
func isForeignPlatformOrSpecialTag(tag string) bool {
	switch tag {
	case "ignore", "cgo", "gc", "gccgo", "race", "msan", "asan", "boringcrypto", "unix",
		"aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios",
		"js", "linux", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos",
		"386", "amd64", "arm", "arm64", "loong64", "mips", "mips64", "mips64le", "mipsle",
		"ppc64", "ppc64le", "riscv64", "s390x", "sparc64", "wasm":
		return true
	}
	return strings.HasPrefix(tag, "go1.")
}

func minimalCustomTagsForExpr(expr constraint.Expr) ([]string, bool) {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		if isDefaultHostTag(e.Tag) {
			return nil, true
		}
		if isForeignPlatformOrSpecialTag(e.Tag) || strings.TrimSpace(e.Tag) == "" {
			return nil, false
		}
		return []string{e.Tag}, true
	case *constraint.NotExpr:
		// If the negated inner expression is already false under host defaults,
		// `!inner` is already satisfied with zero extra tags.
		if !e.X.Eval(isDefaultHostTag) {
			return nil, true
		}
		return nil, false
	case *constraint.AndExpr:
		left, lok := minimalCustomTagsForExpr(e.X)
		if !lok {
			return nil, false
		}
		right, rok := minimalCustomTagsForExpr(e.Y)
		if !rok {
			return nil, false
		}
		return mergeUniqueStrings(left, right), true
	case *constraint.OrExpr:
		left, lok := minimalCustomTagsForExpr(e.X)
		right, rok := minimalCustomTagsForExpr(e.Y)
		switch {
		case lok && rok:
			if len(left) <= len(right) {
				return left, true
			}
			return right, true
		case lok:
			return left, true
		case rok:
			return right, true
		default:
			return nil, false
		}
	default:
		return nil, false
	}
}

func mergeUniqueStrings(a, b []string) []string {
	if len(a) == 0 {
		return append([]string(nil), b...)
	}
	if len(b) == 0 {
		return append([]string(nil), a...)
	}
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// buildTagsAlreadyConfigured reports whether GOFLAGS or cfg's custom buildFlags
// already enable every tag in tags.
func buildTagsAlreadyConfigured(tags []string, cfg lsp.ServerConfig) bool {
	if len(tags) == 0 {
		return true
	}
	active := map[string]bool{}
	collectFromFlags := func(flags []string) {
		for i := 0; i < len(flags); i++ {
			f := strings.TrimSpace(flags[i])
			var val string
			switch {
			case strings.HasPrefix(f, "-tags="):
				val = strings.TrimPrefix(f, "-tags=")
			case strings.HasPrefix(f, "--tags="):
				val = strings.TrimPrefix(f, "--tags=")
			case (f == "-tags" || f == "--tags") && i+1 < len(flags):
				i++
				val = flags[i]
			}
			val = strings.Trim(val, `"'`)
			for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' }) {
				if part != "" {
					active[part] = true
				}
			}
		}
	}
	if gf := strings.TrimSpace(os.Getenv("GOFLAGS")); gf != "" {
		collectFromFlags(strings.Fields(gf))
	}
	collectFromFlags(cfg.ExtraBuildFlags)
	for _, m := range []map[string]any{cfg.InitOptions, cfg.Settings} {
		if m == nil {
			continue
		}
		if raw, ok := m["buildFlags"]; ok {
			switch v := raw.(type) {
			case []string:
				collectFromFlags(v)
			case []any:
				var ss []string
				for _, item := range v {
					if s, ok := item.(string); ok {
						ss = append(ss, s)
					}
				}
				collectFromFlags(ss)
			}
		}
	}
	for _, t := range tags {
		if !active[t] {
			return false
		}
	}
	return true
}
