package git

import (
	"context"
	"strings"
	"testing"
)

func TestParseRemoteURL(t *testing.T) {
	aliases := map[string]string{
		"gh-personal": "github.com",
		"gh-work":     "github.com",
		"gl-corp":     "gitlab.corp.internal",
	}
	resolve := func(alias string) string {
		if v, ok := aliases[alias]; ok {
			return v
		}
		return strings.ToLower(alias)
	}

	tests := []struct {
		name      string
		remName   string
		rawURL    string
		resolveFn func(string) string
		wantOK    bool
		want      RemoteInfo
	}{
		{
			name:      "SCP github.com with .git",
			remName:   "origin",
			rawURL:    "git@github.com:banmashushu/gode.git",
			resolveFn: resolve,
			wantOK:    true,
			want: RemoteInfo{
				Name:      "origin",
				RawURL:    "git@github.com:banmashushu/gode.git",
				HostAlias: "github.com",
				Host:      "github.com",
				Owner:     "banmashushu",
				Repo:      "gode",
				Provider:  "github",
			},
		},
		{
			name:      "SCP SSH alias resolves canonical host while preserving HostAlias",
			remName:   "origin",
			rawURL:    "git@gh-personal:banmashushu/gode.git",
			resolveFn: resolve,
			wantOK:    true,
			want: RemoteInfo{
				Name:      "origin",
				RawURL:    "git@gh-personal:banmashushu/gode.git",
				HostAlias: "gh-personal",
				Host:      "github.com",
				Owner:     "banmashushu",
				Repo:      "gode",
				Provider:  "github",
			},
		},
		{
			name:      "SCP without user prefix and without .git",
			remName:   "origin",
			rawURL:    "gh-work:chowbus/order-service",
			resolveFn: resolve,
			wantOK:    true,
			want: RemoteInfo{
				Name:      "origin",
				RawURL:    "gh-work:chowbus/order-service",
				HostAlias: "gh-work",
				Host:      "github.com",
				Owner:     "chowbus",
				Repo:      "order-service",
				Provider:  "github",
			},
		},
		{
			name:      "SCP GitLab nested subgroups",
			remName:   "origin",
			rawURL:    "git@gl-corp:group/sub/deep/repo.git",
			resolveFn: resolve,
			wantOK:    true,
			want: RemoteInfo{
				Name:      "origin",
				RawURL:    "git@gl-corp:group/sub/deep/repo.git",
				HostAlias: "gl-corp",
				Host:      "gitlab.corp.internal",
				Owner:     "group/sub/deep",
				Repo:      "repo",
				Provider:  "gitlab",
			},
		},
		{
			name:      "SCP leading and trailing slashes around .git",
			remName:   "origin",
			rawURL:    "git@github.com:/owner/my.repo.git/",
			resolveFn: resolve,
			wantOK:    true,
			want: RemoteInfo{
				Name:      "origin",
				RawURL:    "git@github.com:/owner/my.repo.git/",
				HostAlias: "github.com",
				Host:      "github.com",
				Owner:     "owner",
				Repo:      "my.repo",
				Provider:  "github",
			},
		},
		{
			name:      "ssh:// URL with port and alias resolution",
			remName:   "origin",
			rawURL:    "ssh://git@gh-personal:2222/banmashushu/gode.git",
			resolveFn: resolve,
			wantOK:    true,
			want: RemoteInfo{
				Name:      "origin",
				RawURL:    "ssh://git@gh-personal:2222/banmashushu/gode.git",
				HostAlias: "gh-personal",
				Host:      "github.com",
				Owner:     "banmashushu",
				Repo:      "gode",
				Provider:  "github",
			},
		},
		{
			name:      "https:// URL with credentials and port does not invoke SSH resolver",
			remName:   "upstream",
			rawURL:    "https://x-access-token:tok@GitHub.COM:443/banmashushu/gode.git",
			resolveFn: func(string) string { t.Fatalf("SSH resolver must not be called for https"); return "" },
			wantOK:    true,
			want: RemoteInfo{
				Name:      "upstream",
				RawURL:    "https://x-access-token:tok@GitHub.COM:443/banmashushu/gode.git",
				HostAlias: "",
				Host:      "github.com",
				Owner:     "banmashushu",
				Repo:      "gode",
				Provider:  "github",
			},
		},
		{
			name:      "https:// GitHub Enterprise host containing github",
			remName:   "origin",
			rawURL:    "https://github.acme.internal/platform/api",
			resolveFn: nil,
			wantOK:    true,
			want: RemoteInfo{
				Name:     "origin",
				RawURL:   "https://github.acme.internal/platform/api",
				Host:     "github.acme.internal",
				Owner:    "platform",
				Repo:     "api",
				Provider: "github",
			},
		},
		{
			name:      "http:// unknown corporate host with nested path",
			remName:   "corp",
			rawURL:    "http://git.corp.internal:8080/team/sub/app/",
			resolveFn: nil,
			wantOK:    true,
			want: RemoteInfo{
				Name:     "corp",
				RawURL:   "http://git.corp.internal:8080/team/sub/app/",
				Host:     "git.corp.internal",
				Owner:    "team/sub",
				Repo:     "app",
				Provider: "unknown",
			},
		},
		{
			name:   "reject local unix path",
			rawURL: "/tmp/origin.git",
			wantOK: false,
		},
		{
			name:   "reject relative path",
			rawURL: "../origin.git",
			wantOK: false,
		},
		{
			name:   "reject file:// URL",
			rawURL: "file:///tmp/origin.git",
			wantOK: false,
		},
		{
			name:   "reject Windows drive path",
			rawURL: `C:\Users\dev\repo.git`,
			wantOK: false,
		},
		{
			name:   "reject URL without owner segment",
			rawURL: "https://github.com/onlyrepo.git",
			wantOK: false,
		},
		{
			name:   "reject empty URL",
			rawURL: "   ",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseRemoteURL(tc.remName, tc.rawURL, tc.resolveFn)
			if ok != tc.wantOK {
				t.Fatalf("ParseRemoteURL(%q, %q) ok=%v (got %+v), want ok=%v", tc.remName, tc.rawURL, ok, got, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Fatalf("ParseRemoteURL(%q, %q) =\n  %+v\nwant:\n  %+v", tc.remName, tc.rawURL, got, tc.want)
			}
		})
	}
}

func TestResolveSSHHostname(t *testing.T) {
	ctx := context.Background()

	if got := ResolveSSHHostname(ctx, ""); got != "" {
		t.Fatalf("ResolveSSHHostname(\"\") = %q, want empty", got)
	}
	if got := ResolveSSHHostname(ctx, "GitHub.COM"); got != "github.com" {
		t.Fatalf("ResolveSSHHostname(GitHub.COM) = %q, want github.com", got)
	}
	if got := ResolveSSHHostname(ctx, "GitLab.COM"); got != "gitlab.com" {
		t.Fatalf("ResolveSSHHostname(GitLab.COM) = %q, want gitlab.com", got)
	}
	// Flag-like aliases must never be passed as flags to ssh.
	if got := ResolveSSHHostname(ctx, "-oProxyCommand=evil"); got != "-oproxycommand=evil" {
		t.Fatalf("ResolveSSHHostname(flag) = %q", got)
	}

	// Non-configured alias should resolve cleanly (typically lowercased itself) and populate cache.
	alias := "gode-nonexistent-ssh-alias-test.invalid"
	first := ResolveSSHHostname(ctx, alias)
	if first != alias {
		t.Fatalf("ResolveSSHHostname(%q) = %q, want %q", alias, first, alias)
	}
	sshHostCacheMu.RLock()
	cached, ok := sshHostCache[alias]
	sshHostCacheMu.RUnlock()
	if !ok || cached != first {
		t.Fatalf("expected alias %q to be cached as %q, got ok=%v cached=%q", alias, first, ok, cached)
	}
}

func TestRepoRemoteQueriesAndPrimarySelection(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	runGitCmd(t, dir, "init", "-b", "main")
	repo := NewRepo(dir)

	// No remotes yet.
	if rems, err := repo.ListRemotes(ctx); err != nil || len(rems) != 0 {
		t.Fatalf("ListRemotes(empty) = (%+v, %v), want empty nil", rems, err)
	}
	if _, err := repo.PrimaryRemoteInfo(ctx); err == nil {
		t.Fatalf("expected error from PrimaryRemoteInfo when no remotes exist")
	}

	// Add a custom non-origin/non-upstream remote first.
	runGitCmd(t, dir, "remote", "add", "fork", "https://github.com/alice/gode.git")
	urlOut, err := repo.RemoteURL(ctx, "fork")
	if err != nil || urlOut != "https://github.com/alice/gode.git" {
		t.Fatalf("RemoteURL(fork) = (%q, %v)", urlOut, err)
	}
	if _, err := repo.RemoteURL(ctx, "-bad"); err == nil {
		t.Fatalf("expected error on invalid remote name")
	}

	primary, err := repo.PrimaryRemoteInfo(ctx)
	if err != nil || primary.Name != "fork" || primary.Owner != "alice" || primary.Repo != "gode" {
		t.Fatalf("PrimaryRemoteInfo(only fork) = (%+v, %v)", primary, err)
	}

	// Add a local bare path as origin + a valid upstream remote:
	// origin URL is unparseable as hosting remote, so PrimaryRemoteInfo should pick upstream!
	runGitCmd(t, dir, "remote", "add", "origin", "/tmp/local-bare.git")
	runGitCmd(t, dir, "remote", "add", "upstream", "https://github.com/banmashushu/gode.git")
	primary, err = repo.PrimaryRemoteInfo(ctx)
	if err != nil || primary.Name != "upstream" || primary.Owner != "banmashushu" {
		t.Fatalf("PrimaryRemoteInfo(local origin + valid upstream) = (%+v, %v)", primary, err)
	}

	// Update origin to a valid GitHub URL: origin should now win over upstream and fork.
	runGitCmd(t, dir, "remote", "set-url", "origin", "https://github.com/org/gode.git")
	rems, err := repo.ListRemotes(ctx)
	if err != nil || len(rems) != 3 {
		t.Fatalf("ListRemotes(3 valid) = (%+v, %v)", rems, err)
	}
	primary, err = repo.PrimaryRemoteInfo(ctx)
	if err != nil || primary.Name != "origin" || primary.Owner != "org" || primary.Repo != "gode" {
		t.Fatalf("PrimaryRemoteInfo(valid origin) = (%+v, %v)", primary, err)
	}
}
