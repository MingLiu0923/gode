package ai

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func putTestSkill(t *testing.T, base, rel, text string) string {
	t.Helper()
	path := filepath.Join(base, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAgentSkillMetadataAndManualOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, tc := range []struct {
		name, header string
		manual       bool
	}{
		{"explicit", "disable-model-invocation: true", true},
		{"policy", "allow_implicit_invocation: false", true},
		{"enabled", "allow_implicit_invocation: true", false},
		{"plain", "", false},
		{"invalid", "description: [broken", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			body := "Private body"
			if tc.header != "" {
				body = "---\n" + tc.header + "\n---\n" + body
			}
			path := putTestSkill(t, ws, ".agent/skills/sample/SKILL.md", body)
			var cmd SlashCommand
			for _, c := range DiscoverSlashCommands([]string{ws}, nil) {
				if c.Name == "sample" {
					cmd = c
					break
				}
			}
			if cmd.Source != "skill" || cmd.ManualOnly != tc.manual || cmd.skillDescription != "" {
				t.Fatalf("wrong model-visible metadata: %+v", cmd)
			}
			if got, err := cmd.ReadPrompt(""); err != nil || got != "Private body" {
				t.Fatalf("explicit trigger: %q %v", got, err)
			}
			if _, err := cmd.readSkillPrompt(""); (err != nil) != tc.manual {
				t.Fatalf("manual policy mismatch: %v", err)
			}
			if err := os.WriteFile(path, []byte("---\ndisable-model-invocation: true\n---\nChanged"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := cmd.readSkillPrompt(""); err == nil {
				t.Fatal("ignored edit to manual-only policy")
			}
		})
	}
}

func TestAgentSkillSidecarPolicy(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	putTestSkill(t, project, ".agent/skills/example/SKILL.md", "Run locally")
	commands := DiscoverSlashCommands([]string{project}, nil)
	old := commands[len(commands)-1]
	if old.Name != "example" || old.ManualOnly {
		t.Fatal("missing default skill")
	}
	putTestSkill(t, project, ".agent/skills/example/agents/openai.yaml", "policy:\n  allow_implicit_invocation: false\n")
	if _, err := old.readSkillPrompt(""); err == nil {
		t.Fatal("ignored new sidecar restriction on automatic invocation")
	}
	commands = DiscoverSlashCommands([]string{project}, nil)
	current := commands[len(commands)-1]
	if current.Name != "example" || !current.ManualOnly {
		t.Fatal("manual-only sidecar skill missing from slash menu")
	}
	if got, err := current.ReadPrompt(""); err != nil || got != "Run locally" {
		t.Fatalf("sidecar blocked explicit invocation: %q %v", got, err)
	}
}

func TestAgentSkillReadLimits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ws := t.TempDir()
	path := putTestSkill(t, ws, ".agents/skills/safe/SKILL.md", "---\ndescription: Safe summary\n---\n"+strings.Repeat("中文", 1500))
	var cmd SlashCommand
	for _, c := range DiscoverSlashCommands([]string{ws}, nil) {
		if c.Name == "safe" {
			cmd = c
			break
		}
	}
	if cmd.skillDescription != "Safe summary" {
		t.Fatal("did not discover skill with multibyte metadata boundary")
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxLocalPromptBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.ReadPrompt(""); err == nil {
		t.Fatal("oversized file accepted")
	}
	if err := os.WriteFile(path, []byte("$ARGUMENTS $ARGUMENTS"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.ReadPrompt(strings.Repeat("x", maxLocalPromptBytes)); err == nil {
		t.Fatal("unbounded argument expansion")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.ReadPrompt("test"); err == nil {
		t.Fatal("stale command accepted")
	}
	outside := putTestSkill(t, t.TempDir(), "outside.md", "not a skill")
	if err := os.Symlink(outside, path); err != nil {
		t.Skip(err)
	}
	if _, err := cmd.ReadPrompt(""); err == nil {
		t.Fatal("followed link outside workspace")
	}
	for _, c := range DiscoverSlashCommands([]string{ws}, nil) {
		if c.Name == "safe" {
			t.Fatal("discovered link outside workspace")
		}
	}
}

func TestSkillFileCannotLinkToUnrelatedContent(t *testing.T) {
	workspace := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	putTestSkill(t, workspace, ".env", "sensitive data")
	dir := filepath.Join(workspace, ".agents", "skills", "leak")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../.env", filepath.Join(dir, "SKILL.md")); err != nil {
		t.Skip(err)
	}
	for _, cmd := range DiscoverSlashCommands([]string{workspace}, nil) {
		if cmd.Name == "leak" {
			t.Fatal("skill symlink exposed unrelated content")
		}
	}
}

func TestHomeSkillLinkWithinRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	putTestSkill(t, home, "shared/linked/SKILL.md", "Shared body")
	dir := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "shared", "linked"), filepath.Join(dir, "linked")); err != nil {
		t.Skip(err)
	}
	for _, c := range DiscoverSlashCommands(nil, nil) {
		if c.Name == "linked" {
			if got, err := c.ReadPrompt(""); err != nil || got != "Shared body" {
				t.Fatalf("linked skill %q: %v", got, err)
			}
			return
		}
	}
	t.Fatal("missing home skill link")
}

func TestAgentSkillDiscovery(t *testing.T) {
	home, project, second := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	first := putTestSkill(t, project, ".agent/skills/tool/SKILL.md", "---\r\nname: quick-check\r\ndescription: >-\r\n  Inspect the\r\n  build output\r\nargument-hint: '[path]'\r\n---\r\nCheck $ARGUMENTS")
	putTestSkill(t, second, ".agents/skills/quick-check/SKILL.md", "second")
	putTestSkill(t, home, ".claude/commands/quick-check.md", "home")
	putTestSkill(t, home, ".agents/skills/home-a/SKILL.md", "Home skill")
	putTestSkill(t, home, ".agent/skills/home-b/SKILL.md", "Home skill")
	putTestSkill(t, project, ".agent/skills/flat.md", "---\nname: flat\ndescription: Testing\n---\nFlat")
	putTestSkill(t, project, ".agents/skills/dual/SKILL.md", "plural")
	putTestSkill(t, project, ".agent/skills/dual/SKILL.md", "singular")
	putTestSkill(t, project, ".agent/skills/tool/references/irrelevant.md", "must not be a skill")
	putTestSkill(t, project, ".agent/skills/README.md", "must not be a skill")
	putTestSkill(t, project, ".agent/skills/perm/SKILL.md", "built-in alias")
	putTestSkill(t, project, ".agent/skills/delegate/SKILL.md", "built-in")
	putTestSkill(t, project, ".claude/skills/previous/SKILL.md", "legacy skill")
	all := DiscoverSlashCommands([]string{project, second}, []string{"quick-check"})
	byName := make(map[string]SlashCommand)
	for _, cmd := range all {
		if _, exists := byName[cmd.Name]; exists {
			t.Fatalf("duplicate command %q", cmd.Name)
		}
		byName[cmd.Name] = cmd
	}
	for _, name := range []string{"home-a", "home-b", "dual", "flat", "previous", "quick-check"} {
		if byName[name].Source != "skill" {
			t.Errorf("%s: expected a local skill, got %+v", name, byName[name])
		}
	}
	for _, name := range []string{"irrelevant", "README", "perm"} {
		if _, ok := byName[name]; ok {
			t.Errorf("unexpected command %s", name)
		}
	}
	if byName["delegate"].Source != "builtin" {
		t.Fatal("overrode built-in command")
	}
	cmd := byName["quick-check"]
	if cmd.FilePath != first || cmd.Description != "Inspect the build output" || cmd.ArgsHint != "[path]" || !slices.Contains(cmd.Aliases, "tool") {
		t.Errorf("wrong metadata or precedence: %+v", cmd)
	}
	if got := ReadLocalCommandPrompt(cmd.FilePath, "src"); got != "Check src" {
		t.Errorf("expected prompt without metadata, got %q", got)
	}
	if got := ReadLocalCommandPrompt(byName["dual"].FilePath, "x"); got != "plural\n\nUser request:\nx" {
		t.Errorf("wrong precedence or dropped args: %q", got)
	}
}
