package ai

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func agentFile(t *testing.T, base, rel, body string) string {
	t.Helper()
	path := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAgentRuleLayoutsAndLimits(t *testing.T) {
	root := t.TempDir()
	agentFile(t, root, "AGENTS.md", strings.Repeat("很长的项目规则", 4000))
	agentFile(t, root, "CLAUDE.md", strings.Repeat("很长的模型规则", 4000))
	wants := []string{".agents/rules.md", ".agents/rules/api/db.md", ".agent/rules/client.mdc", ".agent/rule/quality.txt", ".agent/rule.md", ".agents/rule/review.md"}
	for _, w := range wants {
		agentFile(t, root, w, "Use "+w)
	}
	agentFile(t, root, ".agent/rule/private.json", "skip-secret")
	agentFile(t, root, ".agent/rule/binary.md", "skip-secret\x00")
	agentFile(t, root, ".agents/skills/check/SKILL.md", "skip-secret")
	secret := agentFile(t, t.TempDir(), "secret.md", "skip-secret")
	_ = os.Symlink(secret, filepath.Join(root, ".agent/rules/escape.md"))
	agentFile(t, root, ".env", "skip-secret")
	_ = os.Symlink("../../.env", filepath.Join(root, ".agent/rules/linked.md"))
	got, names := LoadProjectRules([]string{root})
	for _, w := range wants {
		if !slices.Contains(names, w) || !strings.Contains(got, "Use "+w) {
			t.Errorf("missing %s in %v", w, names)
		}
	}
	if strings.Contains(got, "skip-secret") || !utf8.ValidString(got) || len(got) > maxTotalRulesBytes {
		t.Fatalf("unsafe rules %d bytes %v", len(got), names)
	}
	again, labels := LoadProjectRules([]string{root})
	if again != got || !slices.Equal(names, labels) {
		t.Fatal("unstable order")
	}
}

func TestAgentRuleAliasesAndMultipleRoots(t *testing.T) {
	base := t.TempDir()
	a, b := filepath.Join(base, "service"), filepath.Join(base, "web")
	agentFile(t, a, ".agent/rules/a.md", "shared rule")
	agentFile(t, b, ".agents/rule", "frontend rule")
	_ = os.Symlink("a.md", filepath.Join(a, ".agent/rules/b.md"))
	text, names := LoadProjectRules([]string{a, b})
	if !slices.Equal(names, []string{"service/.agent/rules/a.md", "web/.agents/rule"}) || strings.Count(text, "shared rule") != 1 {
		t.Fatalf("unexpected %v", names)
	}
}

func TestAgentRuleBudgetKeepsShortFilesIntact(t *testing.T) {
	body := strings.Repeat("x", 7000) + "end."
	prompt, _ := joinRuleFiles([]ruleFile{{"AGENTS.md", body}, {"a.md", "A"}, {"b.md", "B"}, {"c.md", "C"}})
	if !strings.Contains(prompt, body) {
		t.Fatal("truncated a file that fits the total budget")
	}
}
