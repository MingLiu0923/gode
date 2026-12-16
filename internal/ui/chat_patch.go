package ui

import (
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Chat patches are exact edits to existing buffers. Never feed generated
// text to a shell or git apply. Reject the entire set on any ambiguity.
var (
	errChatPatch   = errors.New("invalid chat patch")
	chatHunkHeader = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$`)
	chatPatchIndex = regexp.MustCompile(`^index [0-9a-fA-F]+\.\.[0-9a-fA-F]+(?: 100(?:644|755))?$`)
)

type chatFilePatch struct {
	path  string
	hunks []chatPatchHunk
}

type chatPatchHunk struct {
	start, newStart int
	old, new        []string
}

func parseChatPatch(raw string) ([]chatFilePatch, error) {
	if strings.ContainsRune(raw, 0) {
		return nil, errChatPatch
	}
	raw = strings.TrimSuffix(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	lines := strings.Split(raw, "\n")
	var files []chatFilePatch
	seen := map[string]bool{}
	for len(lines) > 0 {
		gitLine := ""
		if strings.HasPrefix(lines[0], "diff --git ") {
			gitLine = lines[0]
			lines = lines[1:]
			if len(lines) > 0 && chatPatchIndex.MatchString(lines[0]) {
				lines = lines[1:]
			}
		}
		if len(lines) < 3 || !strings.HasPrefix(lines[0], "--- ") || !strings.HasPrefix(lines[1], "+++ ") {
			return nil, errChatPatch
		}
		old, newPath := lines[0][4:], lines[1][4:]
		if strings.HasPrefix(old, "a/") && strings.HasPrefix(newPath, "b/") {
			old = old[2:]
			newPath = newPath[2:]
		}
		if old != newPath || seen[old] || (gitLine != "" && gitLine != "diff --git a/"+old+" b/"+old) || !filepath.IsLocal(old) || strings.ContainsAny(old, "\\:\t\r") || filepath.ToSlash(filepath.Clean(old)) != old || old != strings.TrimSpace(old) {
			return nil, errChatPatch
		}
		for _, part := range strings.Split(old, "/") {
			if part == "." || part == ".." || strings.EqualFold(part, ".git") {
				return nil, errChatPatch
			}
		}
		seen[old] = true
		file := chatFilePatch{path: old}
		lines = lines[2:]
		for len(lines) > 0 && strings.HasPrefix(lines[0], "@@ ") {
			match := chatHunkHeader.FindStringSubmatch(lines[0])
			if match == nil {
				return nil, errChatPatch
			}
			var nums [4]int
			for i, v := range match[1:] {
				if v == "" {
					nums[i] = 1
					continue
				}
				n, err := strconv.ParseUint(v, 10, 30)
				if err != nil {
					return nil, errChatPatch
				}
				nums[i] = int(n)
			}
			h := chatPatchHunk{start: nums[0], newStart: nums[2]}
			if nums[1] != 0 {
				h.start--
			}
			if nums[3] != 0 {
				h.newStart--
			}
			lines = lines[1:]
			if nums[1]+nums[3] == 0 {
				return nil, errChatPatch
			}
			for len(h.old) < nums[1] || len(h.new) < nums[3] {
				if len(lines) == 0 || len(lines[0]) == 0 {
					return nil, errChatPatch
				}
				line := lines[0]
				lines = lines[1:]
				content := line[1:] + "\n"
				if len(lines) > 0 && lines[0] == `\ No newline at end of file` {
					content = line[1:]
					lines = lines[1:]
				}
				switch line[0] {
				case ' ':
					h.old = append(h.old, content)
					h.new = append(h.new, content)
				case '-':
					h.old = append(h.old, content)
				case '+':
					h.new = append(h.new, content)
				default:
					return nil, errChatPatch
				}
			}
			if len(h.old) != nums[1] || len(h.new) != nums[3] {
				return nil, errChatPatch
			}
			file.hunks = append(file.hunks, h)
		}
		if len(file.hunks) == 0 {
			return nil, errChatPatch
		}
		files = append(files, file)
	}
	return files, nil
}

func (p chatFilePatch) apply(text string) (string, error) {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var result []string
	pos := 0
	for _, h := range p.hunks {
		if h.start < pos || h.start+len(h.old) > len(lines) {
			return "", errChatPatch
		}
		result = append(result, lines[pos:h.start]...)
		if len(result) != h.newStart {
			return "", errChatPatch
		}
		for i, old := range h.old {
			if old != lines[h.start+i] {
				return "", errChatPatch
			}
		}
		pos = h.start + len(h.old)
		result = append(result, h.new...)
	}
	result = append(result, lines[pos:]...)
	for i, s := range result {
		if i+1 < len(result) && !strings.HasSuffix(s, "\n") {
			return "", errChatPatch
		}
	}
	output := strings.Join(result, "")
	if output == text {
		return "", errChatPatch
	}
	return output, nil
}
