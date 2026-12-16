package ai

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// CommandContext is a snapshot of one tool call, independent of the editor,
// Git pin and the settings of subsequent turns. Directory is the launch
// directory. A literal leading cd changes TargetDir, never Directory.
type CommandContext struct {
	args                      []string // structured argv is never converted into a shell script
	workspaceRoot, launchPath string   // trusted roots captured with the turn
	Text                      string   `json:"text"`
	Directory                 string   `json:"directory,omitempty"`
	TargetDir                 string   `json:"target_dir,omitempty"`
	Project                   string   `json:"project,omitempty"`
	ScopeRoot                 string   `json:"scope_root,omitempty"`
	OutsideWorkspace          bool     `json:"outside_workspace,omitempty"`
	Replayable                bool     `json:"replayable,omitempty"`
}

func isCommandTool(name, kind string) bool {
	if strings.EqualFold(kind, "execute") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell", "sh", "zsh", "powershell", "terminal", "exec", "execute", "run", "run_command", "exec_command", "execute_command", "run_shell_command", "shell_command", "run_in_terminal", "run_terminal_cmd", "shellcommand":
		return true
	}
	return false
}

func hasCommandInput(input string) bool {
	var args map[string]json.RawMessage
	return json.Unmarshal([]byte(input), &args) == nil && (args["command"] != nil || args["cmd"] != nil || args["command_line"] != nil)
}

// Extract just a simple, literal directory. Never evaluate a shell expression
// or reconstruct a command from a display title, tool result or model prose.
var literalCD = regexp.MustCompile(`^cd[ \t]+(?:--[ \t]+)?(?:'([^'\r\n]+)'|"([^"$\x60\r\n]+)"|([^ \t\r\n;&|$\x60\\'"(){}*?!<>~\[\]]+))[ \t]*(?:&&|;|\r?\n|$)`)

// In a double-quoted cd, only accept backslashes as separators in a
// literal Windows drive path. Keep shell escapes and variable expansion
// out of the directory used for approval and terminal replay.
var literalWindowsDriveDir = regexp.MustCompile(`^[A-Za-z]:(?:\\[^\\%!:*?<>|\x00-\x1f]+)+$`)

func commandTarget(dir, cmd string) string {
	if dir == "" {
		return ""
	}
	cmd = strings.TrimSpace(cmd)
	if target, gitC := gitCommandDir(dir, cmd); gitC {
		return target
	}
	if cmd != "cd" && !strings.HasPrefix(cmd, "cd ") && !strings.HasPrefix(cmd, "cd\t") {
		return dir
	}
	path := literalCDPath(cmd, filepath.Separator == '\\')
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return filepath.Clean(path)
}

func literalCDPath(cmd string, windows bool) string {
	m := literalCD.FindStringSubmatch(cmd)
	if m == nil {
		return ""
	}
	if strings.Contains(m[2], `\`) && (!windows || !literalWindowsDriveDir.MatchString(m[2])) {
		return ""
	}
	path := m[1] + m[2] + m[3]
	if strings.HasPrefix(path, "-") {
		return ""
	}
	return path
}

func realCommandPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

var commandInputKeys = []string{"command", "cmd", "command_line", "script"}
var commandDirectoryKeys = []string{"cwd", "workdir", "work_dir", "working_directory", "workingDirectory", "dir", "directory"}

func (req TurnRequest) commandContext(input string) *CommandContext {
	var args map[string]json.RawMessage
	_ = json.Unmarshal([]byte(input), &args)
	arg := func(keys ...string) json.RawMessage {
		for _, k := range keys {
			if v := args[k]; len(v) > 0 && string(v) != "null" {
				return v
			}
		}
		return nil
	}
	c := &CommandContext{Directory: req.PrimaryRoot, ScopeRoot: req.ScopeRoot}
	if raw := arg(commandDirectoryKeys...); raw != nil {
		var dir string
		if json.Unmarshal(raw, &dir) != nil || dir == "" || strings.ContainsAny(dir, "$\x00") || strings.HasPrefix(dir, "~") {
			c.Directory = ""
		} else if filepath.IsAbs(dir) {
			c.Directory = filepath.Clean(dir)
		} else {
			c.Directory = filepath.Join(req.PrimaryRoot, dir)
		}
	}
	if !filepath.IsAbs(c.Directory) {
		c.Directory = ""
	}
	raw := arg(commandInputKeys...)
	script := json.Unmarshal(raw, &c.Text) == nil
	if !script {
		var argv []string
		if json.Unmarshal(raw, &argv) == nil && len(argv) > 0 {
			c.Text = string(raw)
			c.args = argv
		}
	}
	if arg("args", "argv") != nil {
		c.Text = input
		script = false
	}
	c.TargetDir = commandTarget(c.Directory, c.Text)
	if c.Directory != "" && len(c.args) > 1 && c.args[0] == "git" && strings.HasPrefix(c.args[1], "-C") {
		c.TargetDir = gitCwd(c.Directory, c.args)
	}
	if c.TargetDir == "" {
		return c
	}
	c.Replayable = script && c.Complete() && arg("env", "environment", "shell", "stdin") == nil
	target := realCommandPath(c.TargetDir)
	launch := realCommandPath(c.Directory)
	best := 0
	consider := func(dir, name string) {
		if dir == "" {
			return
		}
		dir = realCommandPath(dir)
		if localTo(dir, launch) {
			c.launchPath = launch
		}
		rel, err := filepath.Rel(dir, target)
		if err == nil && filepath.IsLocal(rel) && len(dir) > best {
			c.Project = name
			c.workspaceRoot = dir
			best = len(dir)
		}
	}
	for _, r := range req.WorkspaceRoots {
		consider(r.Dir, r.Name)
	}
	if len(req.WorkspaceRoots) == 0 {
		consider(req.PrimaryRoot, filepath.Base(req.PrimaryRoot))
	}
	c.OutsideWorkspace = best == 0
	return c
}

// Complete reports whether the provider supplied a command rather than
// an empty or abbreviated preview. Go package patterns such as ./... are
// executable input, not an ellipsis added by a display formatter.
func (c *CommandContext) Complete() bool {
	if c == nil {
		return false
	}
	s := strings.TrimSpace(c.Text)
	return s != "" && !strings.ContainsRune(s, 0) && !strings.HasSuffix(s, "…") &&
		(!strings.HasSuffix(s, "...") || strings.HasSuffix(s, "/..."))
}

func (c *CommandContext) needsReview() bool {
	return c != nil && (!c.Complete() || c.TargetDir == "" || c.OutsideWorkspace || c.ScopeRoot != "" && c.Project != c.ScopeRoot)
}

func (req TurnRequest) nativeApproval(provider, name, kind, input, title string) PendingApproval {
	meta := ClassifyTool(name, input)
	p := PendingApproval{SessionID: req.SessionID, Provider: provider, ToolName: meta.CanonicalName, Category: meta.Category,
		Verb: meta.Verb, Target: meta.Target, InputJSON: input, Preview: truncateApprovalPreview(input),
		Reason: "代理请求执行此操作", ReasonEN: "The agent requested permission for this action."}
	if p.Target == "" {
		p.Target = title
	}
	if p.Target == "" {
		p.Target = name
	}
	switch {
	case isCommandTool(name, "") || hasCommandInput(input) || kind == "execute" && meta.Category == "exec":
		p.Category = "exec"
		p.Command = req.commandContext(input)
		p.backendID = req.approvalBackendID
		p.canRemember = isCommandTool(name, kind) && !req.DisableTools && req.schedulePermission == "" && !req.requireMCPAttach && req.Mode != ModePlan && req.Mode != ModeAsk && req.Approval != ApprovalReadOnly && req.Approval != ApprovalBypass
		var data struct {
			Description string `json:"description"`
		}
		if json.Unmarshal([]byte(input), &data) == nil && data.Description != "" {
			p.Reason = data.Description
			p.ReasonEN = data.Description
		}
	case kind == "delete":
		p.Category = "delete"
	case kind == "edit" && meta.Category != "git_write":
		p.Category = "edit"
	}
	return p
}

// Only a failed, structured command result may offer manual recovery.
// Never turn a message, a previous decision or an imported log into a grant.
func (req TurnRequest) blockedCommand(e Event) *CommandContext {
	if e.Kind != EventToolDone || !e.IsError || e.permissionHandled || e.ToolCallID == "" || !isCommandTool(e.ToolName, e.toolKind) ||
		req.DisableTools || req.schedulePermission != "" || req.Mode == ModeAsk || req.Mode == ModePlan || req.Approval == ApprovalReadOnly {
		return nil
	}
	err := strings.ToLower(strings.TrimSpace(e.Output))
	err = strings.TrimPrefix(err, "error: ")
	switch strings.TrimSuffix(err, ".") {
	case "this command requires approval", "command requires approval", "approval required", "requires approval", "此命令需要审批":
	default:
		return nil
	}
	cmd := req.commandContext(e.InputJSON)
	if strings.TrimSpace(cmd.Text) == "" {
		return nil
	}
	switch strings.ToLower(e.ToolName) {
	case "bash", "shell", "sh", "run_command", "run_shell_command", "shell_command", "exec_command":
	default:
		cmd.Replayable = false
	}
	return cmd
}
