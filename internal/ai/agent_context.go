package ai

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gode/internal/engine"
)

// ContextRoots keeps rule discovery and the slash menu within the same
// selected project. A missing scope must not select a different root.
func ContextRoots(roots []engine.WorkspaceRoot, primary, scope string) []string {
	var dirs []string
	for _, r := range roots {
		if (scope == "" || scope == r.Name) && strings.TrimSpace(r.Dir) != "" {
			dirs = append(dirs, r.Dir)
		}
	}
	if len(dirs) == 0 && scope == "" && strings.TrimSpace(primary) != "" {
		dirs = []string{primary}
	}
	return dirs
}

func (req TurnRequest) contextRoots() []string {
	return ContextRoots(req.WorkspaceRoots, req.PrimaryRoot, req.ScopeRoot)
}

func (cmd SlashCommand) skillLocation(req TurnRequest) string {
	rel, err := filepath.Rel(cmd.localBase, cmd.FilePath)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && cmd.localBase == home {
		return "~/" + filepath.ToSlash(rel)
	}
	if cmd.localBase != req.PrimaryRoot {
		for _, r := range req.WorkspaceRoots {
			if r.Dir == cmd.localBase {
				return r.Name + "/" + filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(rel)
}

const maxSkillCatalogBytes = 12 << 10

// Discover just the metadata for the model. Keep the selected command
// objects in the turn so a tool call cannot supply a path or broaden scope.
func (req *TurnRequest) discoverSkills() {
	req.discoverExtraSkills(false)
}

// Claude Code discovers .claude/skills itself, including links to a
// workspace's .agents or .agent directory. Compare files, not just names.
func (cmd SlashCommand) ClaudeNative() bool {
	if cmd.Source == "claude_cmd" || cmd.Source == "cli" {
		return true
	}
	if cmd.Source != "skill" || cmd.localBase == "" || !strings.EqualFold(filepath.Base(cmd.FilePath), "SKILL.md") {
		return false
	}
	leaf := filepath.Base(filepath.Dir(cmd.FilePath))
	native := filepath.Join(cmd.localBase, ".claude", "skills", leaf, "SKILL.md")
	src, err := os.Stat(cmd.FilePath)
	if err != nil || !src.Mode().IsRegular() {
		return false
	}
	dst, err := os.Stat(native)
	return err == nil && os.SameFile(src, dst)
}

func (req *TurnRequest) discoverExtraSkills(claude bool) {
	req.localSkills = nil
	req.skillCatalog = ""
	if req.DisableTools || req.interactiveAt.IsZero() || req.schedulePermission != "" {
		return
	}
	dirs := req.contextRoots()
	if len(dirs) == 0 {
		return
	}
	var catalog strings.Builder
	for _, cmd := range DiscoverSlashCommands(dirs, nil) {
		if cmd.Source != "skill" || cmd.ManualOnly || (claude && cmd.ClaudeNative()) {
			continue
		}
		// Keep existing .claude commands available via the palette. Claude
		// already manages its own skills, including plugin-specific policies.
		rel, err := filepath.Rel(cmd.localBase, cmd.FilePath)
		if err != nil || !(strings.HasPrefix(filepath.ToSlash(rel), ".agents/skills/") || strings.HasPrefix(filepath.ToSlash(rel), ".agent/skills/")) {
			continue
		}
		file := cmd.skillLocation(*req)
		if file == "" {
			continue
		}
		entry, _ := json.Marshal(struct {
			Name        string `json:"name"`
			Description string `json:"description,omitempty"`
			File        string `json:"file"`
		}{cmd.Name, cmd.skillDescription, file})
		if catalog.Len()+len(entry)+1 > maxSkillCatalogBytes {
			continue
		}
		catalog.Write(entry)
		catalog.WriteByte('\n')
		req.localSkills = append(req.localSkills, cmd)
	}
	req.skillCatalog = catalog.String()
}

// This is a display hint for chat. Non-interactive utilities (including
// automatic commit message generation) consume raw output.
func (req TurnRequest) chatFenceInstructions() string {
	if req.DisableTools || req.interactiveAt.IsZero() || req.schedulePermission != "" {
		return ""
	}
	return "When proposing a Git commit message in chat, put only the draft in a Markdown fence labelled gitcommit so Gode can offer to fill the Git draft.\n"
}

// Each native CLI request gets fresh instructions on stdin. This also works
// with resumed sessions whose system prompt is cached, and keeps rule text
// out of process arguments. Direct API providers receive a system message.
func (req TurnRequest) localInstructions(backend BackendKind) string {
	if req.DisableTools {
		return ""
	}
	var sb strings.Builder
	if backend == BackendACP && req.CLISessionID != "" && len(req.WorkspaceRoots) > 0 && req.schedulePermission == "" {
		// A reused ACP process keeps its original system instructions.
		// Send the current scope again, including a return to all projects.
		if len(req.WorkspaceRoots) == 1 {
			fmt.Fprintf(&sb, "The only project mounted for this request is %q at %s.\n", req.WorkspaceRoots[0].Name, req.WorkspaceRoots[0].Dir)
		}
		appendWorkspaceContext(&sb, req)
		if req.ScopeRoot == "" && len(req.WorkspaceRoots) > 1 {
			sb.WriteString("The current request may refer to all mounted workspace roots.\n")
		}
	}
	files := projectRuleRelPaths
	if backend == BackendClaudeCLI {
		// Claude already loads CLAUDE.md with its own imports and scope.
		// Do not copy it, Cursor or Copilot instructions into the question.
		files = nil
	}
	if rules, _ := loadRules(req.contextRoots(), !req.interactiveAt.IsZero(), files); rules != "" {
		sb.WriteString("<project_rules>\n")
		sb.WriteString(rules)
		sb.WriteString("\n</project_rules>\n")
	}
	if req.skillCatalog != "" {
		sb.WriteString("Use a listed skill when its description matches the user's task. ")
		if backend == BackendOpenAICompat {
			sb.WriteString("Call load_skill by name for the relevant instructions before applying them. ")
		} else {
			sb.WriteString("Read the matching skill file with your file-reading tool before applying it. Resolve ~ under the user home and workspace aliases against the mounted roots. ")
		}
		sb.WriteString("Resolve relative references from the skill directory. Keep the current scope, permissions and approval requirements.\n<available_skills>\n")
		sb.WriteString(req.skillCatalog)
		sb.WriteString("</available_skills>\n")
	}
	return sb.String()
}

func nativeChatPrompt(req TurnRequest) string {
	return chatPromptForCLI(req, BackendACP)
}

func claudeChatPrompt(req TurnRequest) string {
	if req.schedulePermission != "" || req.DisableTools {
		return nativeChatPrompt(req)
	}
	return chatPromptForCLI(req, BackendClaudeCLI)
}

func chatPromptForCLI(req TurnRequest, backend BackendKind) string {
	prompt := buildPromptWithAttachments(req)
	cmd, _, slash := ParseSlashInput(req.Prompt)
	if req.DisableTools || (slash && !strings.Contains(cmd, "/")) {
		return prompt
	}
	req.discoverExtraSkills(backend == BackendClaudeCLI)
	if hints := req.localInstructions(backend); hints != "" {
		return "<ide_instructions>\n" + hints + "</ide_instructions>\n\n" + prompt
	}
	return prompt
}

// Include a base for resolving relative references without sending the
// absolute location of a user's home directory.
func (cmd SlashCommand) ContextPrompt(args string, roots []engine.WorkspaceRoot, primary string) (string, error) {
	body, err := cmd.ReadPrompt(args)
	if err != nil || cmd.Source != "skill" || strings.TrimSpace(body) == "" {
		return body, err
	}
	location := cmd.skillLocation(TurnRequest{WorkspaceRoots: roots, PrimaryRoot: primary})
	return fmt.Sprintf("Skill %s (%s)\n%s", cmd.Name, location, body), nil
}

func (req TurnRequest) loadSkill(args string) (string, bool) {
	var input struct{ Name, Arguments string }
	if req.DisableTools || json.Unmarshal([]byte(args), &input) != nil || input.Name == "" {
		return "Expected an available skill name.", true
	}
	for _, skill := range req.localSkills {
		if !strings.EqualFold(input.Name, skill.Name) || skill.Source != "skill" || skill.ManualOnly {
			continue
		}
		body, err := skill.readSkillPrompt(input.Arguments)
		if err != nil {
			return "Skill unavailable. Check its file and invocation policy.", true
		}
		return fmt.Sprintf("Skill %s (%s)\n%s", skill.Name, skill.skillLocation(req), body), false
	}
	return "Unknown or manual-only skill.", true
}
