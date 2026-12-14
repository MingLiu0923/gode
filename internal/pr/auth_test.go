package pr

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestExtractPRNumbers(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []int
	}{
		{
			name: "squash merge subject",
			in:   "feat(pr): add github provider (#123)",
			want: []int{123},
		},
		{
			name: "merge pull request commit",
			in:   "Merge pull request #456 from banmashushu/feat-pr",
			want: []int{456},
		},
		{
			name: "case insensitive and multiple deduplicated in order",
			in:   "merge PULL request #12 and follow-up (#34) (#12) (#56)",
			want: []int{12, 34, 56},
		},
		{
			name: "ignores plain issue references",
			in:   "fix: resolve #99 without parens",
			want: nil,
		},
		{
			name: "empty",
			in:   "",
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractPRNumbers(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ExtractPRNumbers(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseAndFormatSuggestion(t *testing.T) {
	t.Run("basic round-trip preserving indentation", func(t *testing.T) {
		body := FormatSuggestion("Use errors.Is here", "\tif errors.Is(err, io.EOF) {\n\t\treturn nil\n\t}")
		block, ok := ParseSuggestion(body)
		if !ok {
			t.Fatalf("expected suggestion block in %q", body)
		}
		if block.BeforeText != "Use errors.Is here" {
			t.Fatalf("BeforeText = %q", block.BeforeText)
		}
		wantCode := "\tif errors.Is(err, io.EOF) {\n\t\treturn nil\n\t}"
		if block.Code != wantCode {
			t.Fatalf("Code = %q, want %q", block.Code, wantCode)
		}
		if block.AfterText != "" {
			t.Fatalf("AfterText = %q, want empty", block.AfterText)
		}
	})

	t.Run("before and after prose with CRLF and offset info", func(t *testing.T) {
		raw := "Consider simplifying:\r\n```suggestion:-0+1\r\nreturn a + b\r\n```\r\nThanks!"
		block, ok := ParseSuggestion(raw)
		if !ok {
			t.Fatal("expected ok=true")
		}
		if block.BeforeText != "Consider simplifying:" || block.Code != "return a + b" || block.AfterText != "Thanks!" {
			t.Fatalf("unexpected block: %+v", block)
		}
	})

	t.Run("deletion suggestion (empty code)", func(t *testing.T) {
		body := FormatSuggestion("Remove dead line", "")
		block, ok := ParseSuggestion(body)
		if !ok {
			t.Fatalf("expected deletion suggestion to parse: %q", body)
		}
		if block.Code != "" || block.BeforeText != "Remove dead line" {
			t.Fatalf("unexpected deletion block: %+v", block)
		}
	})

	t.Run("code containing triple backticks uses longer fence", func(t *testing.T) {
		code := "const sample = ```hello```"
		body := FormatSuggestion("", code)
		if !strings.HasPrefix(body, "````suggestion\n") {
			t.Fatalf("expected 4-backtick fence, got %q", body)
		}
		block, ok := ParseSuggestion(body)
		if !ok || block.Code != code {
			t.Fatalf("round-trip failed: ok=%v block=%+v", ok, block)
		}
	})

	t.Run("regular code block or unclosed suggestion returns false", func(t *testing.T) {
		if _, ok := ParseSuggestion("```go\nfmt.Println()\n```"); ok {
			t.Fatal("should not match ```go block")
		}
		if _, ok := ParseSuggestion("```suggestion\nmissing closing fence"); ok {
			t.Fatal("should not match unclosed suggestion fence")
		}
	})
}

func TestGitHubEndpoints(t *testing.T) {
	tests := []struct {
		host       string
		customBase string
		wantREST   string
		wantGQL    string
	}{
		{"", "", "https://api.github.com", "https://api.github.com/graphql"},
		{"github.com", "", "https://api.github.com", "https://api.github.com/graphql"},
		{"git.corp.com", "", "https://git.corp.com/api/v3", "https://git.corp.com/api/graphql"},
		{"https://git.corp.com/", "", "https://git.corp.com/api/v3", "https://git.corp.com/api/graphql"},
		{"git.corp.com", "https://git.corp.com/api/v3/", "https://git.corp.com/api/v3", "https://git.corp.com/api/graphql"},
		{"github.com", "http://127.0.0.1:9999", "http://127.0.0.1:9999", "http://127.0.0.1:9999/graphql"},
		{"github.com", "https://proxy.example/graphql", "https://proxy.example", "https://proxy.example/graphql"},
	}

	for _, tc := range tests {
		rest, gql := GitHubEndpoints(tc.host, tc.customBase)
		if rest != tc.wantREST || gql != tc.wantGQL {
			t.Fatalf("GitHubEndpoints(%q, %q) = (%q, %q), want (%q, %q)",
				tc.host, tc.customBase, rest, gql, tc.wantREST, tc.wantGQL)
		}
	}
}

func TestAuthResolverPrecedence(t *testing.T) {
	secretsMap := map[string]string{
		"keychain:host-only":   "tok-host",
		"keychain:alias-only":  "tok-alias",
		"keychain:host-owner":  "tok-host-owner",
		"keychain:alias-owner": "tok-alias-owner",
	}

	configs := []HostAuthConfig{
		{Provider: "github", Host: "github.com", TokenRef: "keychain:host-only"},
		{Provider: "github", Host: "gh-personal", TokenRef: "keychain:alias-only"},
		{Provider: "github", Host: "github.com", OwnerFilter: "banmashushu", TokenRef: "keychain:host-owner"},
		{Provider: "github", Host: "gh-personal", OwnerFilter: "banmashushu", TokenRef: "keychain:alias-owner", APIBaseURL: "https://api.custom.local"},
	}

	resolver := NewAuthResolver(configs)
	resolver.ResolveSecret = func(ref string) (string, error) {
		if v, ok := secretsMap[ref]; ok {
			return v, nil
		}
		return "", errors.New("not found")
	}
	resolver.RunGH = func(ctx context.Context, args ...string) (string, error) {
		return "", errors.New("gh not invoked")
	}
	resolver.LookupEnv = func(string) string { return "" }

	ctx := context.Background()

	// 1. hostAlias + owner is most specific.
	res, err := resolver.Resolve(ctx, "github.com", "gh-personal", "banmashushu")
	if err != nil || res.Source != "settings" || res.Token != "tok-alias-owner" || res.APIBaseURL != "https://api.custom.local" {
		t.Fatalf("alias+owner mismatch: res=%+v err=%v", res, err)
	}

	// 2. host + owner beats host-only when alias doesn't match.
	res, err = resolver.Resolve(ctx, "github.com", "gh-work", "banmashushu")
	if err != nil || res.Token != "tok-host-owner" {
		t.Fatalf("host+owner mismatch: res=%+v err=%v", res, err)
	}

	// 3. hostAlias beats host-only when owner doesn't match owner-scoped entries.
	res, err = resolver.Resolve(ctx, "github.com", "gh-personal", "other-org")
	if err != nil || res.Token != "tok-alias" {
		t.Fatalf("alias-only mismatch: res=%+v err=%v", res, err)
	}

	// 4. host-only fallback.
	res, err = resolver.Resolve(ctx, "github.com", "", "other-org")
	if err != nil || res.Token != "tok-host" {
		t.Fatalf("host-only mismatch: res=%+v err=%v", res, err)
	}
}

func TestAuthResolverGHMultiAccountAndFallback(t *testing.T) {
	var calls [][]string
	resolver := NewAuthResolver([]HostAuthConfig{
		{Provider: "github", Host: "git.corp.com", APIBaseURL: "https://git.corp.com/api/v3"},
	})
	resolver.LookupEnv = func(string) string { return "" }
	resolver.RunGH = func(ctx context.Context, args ...string) (string, error) {
		cp := make([]string, len(args))
		copy(cp, args)
		calls = append(calls, cp)
		// Succeed when --user banmashushu is passed.
		if len(args) == 6 && args[4] == "--user" && args[5] == "banmashushu" {
			return "gh-personal-token\n", nil
		}
		// Fail for unknown user so fallback without --user is tested.
		if len(args) == 6 && args[4] == "--user" {
			return "", errors.New("no token for user")
		}
		return "gh-default-host-token\n", nil
	}

	ctx := context.Background()

	// Multi-account SSH alias + matching --user succeeds on first attempt.
	res, err := resolver.Resolve(ctx, "github.com", "gh-personal", "banmashushu")
	if err != nil || res.Source != "gh" || res.Token != "gh-personal-token" {
		t.Fatalf("unexpected gh user token result: res=%+v err=%v", res, err)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], []string{"auth", "token", "--hostname", "github.com", "--user", "banmashushu"}) {
		t.Fatalf("unexpected gh calls: %v", calls)
	}

	// Multi-account SSH alias where --user fails falls back to --hostname only AND preserves settings APIBaseURL!
	calls = nil
	res, err = resolver.Resolve(ctx, "git.corp.com", "corp-alias", "team-org")
	if err != nil || res.Source != "gh" || res.Token != "gh-default-host-token" || res.APIBaseURL != "https://git.corp.com/api/v3" {
		t.Fatalf("unexpected gh fallback result: res=%+v err=%v", res, err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 gh calls (--user then fallback), got %v", calls)
	}
	if !reflect.DeepEqual(calls[0], []string{"auth", "token", "--hostname", "git.corp.com", "--user", "team-org"}) ||
		!reflect.DeepEqual(calls[1], []string{"auth", "token", "--hostname", "git.corp.com"}) {
		t.Fatalf("unexpected gh fallback call args: %v", calls)
	}
}

func TestAuthResolverEnvPrecedenceAndCacheTTL(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var ghCalls atomic.Int32
	env := map[string]string{
		"GITHUB_TOKEN":        "env-github",
		"GH_TOKEN":            "env-gh",
		"GH_ENTERPRISE_TOKEN": "env-ghe",
	}

	resolver := NewAuthResolver(nil)
	resolver.CacheTTL = 5 * time.Minute
	resolver.Now = func() time.Time { return now }
	resolver.RunGH = func(ctx context.Context, args ...string) (string, error) {
		ghCalls.Add(1)
		return "", errors.New("gh unavailable")
	}
	resolver.LookupEnv = func(k string) string { return env[k] }

	ctx := context.Background()

	// github.com prefers GH_TOKEN over GITHUB_TOKEN.
	res, err := resolver.Resolve(ctx, "github.com", "", "")
	if err != nil || res.Source != "env" || res.Token != "env-gh" {
		t.Fatalf("github.com env mismatch: res=%+v err=%v", res, err)
	}
	if ghCalls.Load() != 1 {
		t.Fatalf("expected 1 gh call, got %d", ghCalls.Load())
	}

	// Second call within TTL hits cache without re-running gh.
	res2, err := resolver.Resolve(ctx, "github.com", "", "")
	if err != nil || res2.Token != "env-gh" || ghCalls.Load() != 1 {
		t.Fatalf("expected cached hit, res=%+v ghCalls=%d", res2, ghCalls.Load())
	}

	// Enterprise host prefers GH_ENTERPRISE_TOKEN.
	resGHE, err := resolver.Resolve(ctx, "git.corp.com", "", "")
	if err != nil || resGHE.Source != "env" || resGHE.Token != "env-ghe" {
		t.Fatalf("GHE env mismatch: res=%+v err=%v", resGHE, err)
	}

	// Advance clock past TTL and change env -> re-resolves cleanly.
	delete(env, "GH_TOKEN")
	now = now.Add(6 * time.Minute)
	res3, err := resolver.Resolve(ctx, "github.com", "", "")
	if err != nil || res3.Source != "env" || res3.Token != "env-github" {
		t.Fatalf("expected fallback to GITHUB_TOKEN after TTL expiry, got %+v err=%v", res3, err)
	}

	// ClearCache invalidates immediately.
	delete(env, "GITHUB_TOKEN")
	resolver.ClearCache()
	resNone, err := resolver.Resolve(ctx, "github.com", "", "")
	if err != nil || resNone.Source != "none" || resNone.Token != "" {
		t.Fatalf("expected source=none after clearing env & cache, got %+v err=%v", resNone, err)
	}
}

func TestAuthResolverConcurrency(t *testing.T) {
	resolver := NewAuthResolver(nil)
	resolver.RunGH = func(ctx context.Context, args ...string) (string, error) {
		return "tok-concurrent", nil
	}
	resolver.LookupEnv = func(string) string { return "" }

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%4 == 0 {
				resolver.ClearCache()
			}
			res, err := resolver.Resolve(context.Background(), "github.com", "", "banmashushu")
			if err != nil || res.Token != "tok-concurrent" {
				t.Errorf("concurrent resolve failed: res=%+v err=%v", res, err)
			}
		}(i)
	}
	wg.Wait()
}
