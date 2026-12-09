package git

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// BlameLine describes one line's Git attribution for Inline Blame and Winc's Gutter Blame column.
type BlameLine struct {
	Line      int // 1-based
	SHA       string
	Author    string
	TimeAgo   string
	Summary   string
	Timestamp int64
	AgeBucket int // 0 = recent (<24h), 1 = medium (<14d), 2 = older
}

// BlameFile runs `git blame --porcelain` on relPath and returns per-line metadata.
func (r *Repo) BlameFile(ctx context.Context, relPath string) ([]BlameLine, error) {
	out, err := r.run(ctx, "blame", "--porcelain", "--", filepath.ToSlash(relPath))
	if err != nil {
		return nil, err
	}

	type commitMeta struct {
		author  string
		ts      int64
		summary string
	}
	metaCache := map[string]*commitMeta{}
	now := time.Now().Unix()

	var result []BlameLine
	lines := strings.Split(out, "\n")
	var curSHA string
	var curLine int

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "\t") {
			// End of one blame stanza -> emit BlameLine.
			m := metaCache[curSHA]
			if m == nil {
				m = &commitMeta{author: "unknown"}
			}
			shortSHA := curSHA
			if len(shortSHA) > 7 {
				shortSHA = shortSHA[:7]
			}
			if strings.HasPrefix(curSHA, "0000000") {
				shortSHA = "working"
			}
			ageSec := now - m.ts
			bucket := 2
			if ageSec < 86400 {
				bucket = 0
			} else if ageSec < 14*86400 {
				bucket = 1
			}
			result = append(result, BlameLine{
				Line:      curLine,
				SHA:       shortSHA,
				Author:    m.author,
				TimeAgo:   formatAgeShort(ageSec),
				Summary:   m.summary,
				Timestamp: m.ts,
				AgeBucket: bucket,
			})
			continue
		}

		// Header line: <40-or-64-hex-sha> <origLine> <finalLine> [<numLines>]
		fields := strings.Fields(line)
		if len(fields) >= 3 && (len(fields[0]) == 40 || len(fields[0]) == 64) && isHex(fields[0]) {
			curSHA = fields[0]
			curLine, _ = strconv.Atoi(fields[2])
			if _, ok := metaCache[curSHA]; !ok {
				metaCache[curSHA] = &commitMeta{}
			}
			continue
		}

		if curSHA == "" {
			continue
		}
		m := metaCache[curSHA]
		if strings.HasPrefix(line, "author ") {
			m.author = strings.TrimPrefix(line, "author ")
		} else if strings.HasPrefix(line, "author-time ") {
			m.ts, _ = strconv.ParseInt(strings.TrimPrefix(line, "author-time "), 10, 64)
		} else if strings.HasPrefix(line, "summary ") {
			m.summary = strings.TrimPrefix(line, "summary ")
		}
	}
	return result, nil
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func formatAgeShort(sec int64) string {
	if sec < 60 {
		return "now"
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm", sec/60)
	}
	if sec < 86400 {
		return fmt.Sprintf("%dh", sec/3600)
	}
	if sec < 30*86400 {
		return fmt.Sprintf("%dd", sec/86400)
	}
	if sec < 365*86400 {
		return fmt.Sprintf("%dmo", sec/(30*86400))
	}
	return fmt.Sprintf("%dy", sec/(365*86400))
}
