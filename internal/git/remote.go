package git

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// RemoteInfo holds parsed Git hosting metadata extracted from a Git remote URL.
type RemoteInfo struct {
	Name      string
	RawURL    string
	HostAlias string // original SSH host/alias before ssh -G resolution
	Host      string // canonical hostname (lowercased), e.g. "github.com"
	Owner     string // e.g. "banmashushu"
	Repo      string // e.g. "gode"
	Provider  string // "github", "gitlab", or "unknown"
}

var (
	sshHostCacheMu sync.RWMutex
	sshHostCache   = map[string]string{}
)

// ParseRemoteURL parses an SCP-style SSH, ssh://, http://, or https:// Git
// remote URL into structured RemoteInfo metadata.
//
// When the URL uses SSH and resolveSSHHost is non-nil, HostAlias preserves the
// original SSH host/alias while Host receives the lowercased canonical hostname.
// Nested GitLab group paths (e.g. "group/sub/repo") split into Owner="group/sub"
// and Repo="repo".
func ParseRemoteURL(name, rawURL string, resolveSSHHost func(alias string) string) (RemoteInfo, bool) {
	name = strings.TrimSpace(name)
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return RemoteInfo{}, false
	}

	var (
		rawHost string
		rawPath string
		isSSH   bool
	)

	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return RemoteInfo{}, false
		}
		scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
		switch scheme {
		case "ssh", "git+ssh":
			isSSH = true
		case "https", "http", "git":
			isSSH = false
		default:
			return RemoteInfo{}, false
		}
		rawHost = strings.TrimSpace(u.Hostname())
		if rawHost == "" {
			return RemoteInfo{}, false
		}
		rawPath = u.Path
	} else {
		// Reject local filesystem paths (Unix absolute/relative or Windows paths).
		if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") ||
			strings.HasPrefix(raw, "../") || strings.HasPrefix(raw, "~") ||
			strings.HasPrefix(raw, `\`) {
			return RemoteInfo{}, false
		}
		before, after, ok := strings.Cut(raw, ":")
		if !ok || before == "" || after == "" {
			return RemoteInfo{}, false
		}
		if strings.ContainsAny(before, `/\ `+"\t\r\n") {
			return RemoteInfo{}, false
		}
		// Reject Windows drive letters like "C:repo/path" when there is no user@ prefix.
		if !strings.Contains(before, "@") && len(before) == 1 {
			return RemoteInfo{}, false
		}
		if at := strings.LastIndex(before, "@"); at >= 0 {
			rawHost = strings.TrimSpace(before[at+1:])
		} else {
			rawHost = strings.TrimSpace(before)
		}
		if rawHost == "" || strings.HasPrefix(rawHost, "-") {
			return RemoteInfo{}, false
		}
		rawPath = after
		isSSH = true
	}

	owner, repo, ok := splitRemoteOwnerRepo(rawPath)
	if !ok {
		return RemoteInfo{}, false
	}

	var hostAlias, host string
	if isSSH {
		hostAlias = rawHost
		resolved := rawHost
		if resolveSSHHost != nil {
			if r := strings.TrimSpace(resolveSSHHost(rawHost)); r != "" {
				resolved = r
			}
		}
		host = strings.ToLower(resolved)
	} else {
		host = strings.ToLower(rawHost)
	}
	if host == "" {
		return RemoteInfo{}, false
	}

	return RemoteInfo{
		Name:      name,
		RawURL:    raw,
		HostAlias: hostAlias,
		Host:      host,
		Owner:     owner,
		Repo:      repo,
		Provider:  inferRemoteProvider(host),
	}, true
}

func splitRemoteOwnerRepo(rawPath string) (owner, repo string, ok bool) {
	p := strings.Trim(strings.TrimSpace(rawPath), "/")
	if p == "" {
		return "", "", false
	}
	if strings.HasSuffix(strings.ToLower(p), ".git") {
		p = strings.TrimRight(p[:len(p)-4], "/")
	}
	if p == "" {
		return "", "", false
	}
	parts := strings.Split(p, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", "", false
		}
	}
	repo = parts[len(parts)-1]
	owner = strings.Join(parts[:len(parts)-1], "/")
	return owner, repo, true
}

func inferRemoteProvider(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	switch {
	case h == "github.com" || strings.Contains(h, "github"):
		return "github"
	case strings.Contains(h, "gitlab"):
		return "gitlab"
	default:
		return "unknown"
	}
}

// ResolveSSHHostname resolves an SSH host alias to its canonical lowercased
// hostname by invoking `ssh -G <alias>` with a short 1.5s timeout and caching
// results in memory. For already-canonical public hosts ("github.com",
// "gitlab.com") or on failure, it returns strings.ToLower(alias).
func ResolveSSHHostname(ctx context.Context, alias string) string {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return ""
	}
	lower := strings.ToLower(alias)
	if lower == "github.com" || lower == "gitlab.com" {
		return lower
	}
	if strings.HasPrefix(alias, "-") || strings.ContainsAny(alias, " \t\r\n\x00") {
		return lower
	}

	sshHostCacheMu.RLock()
	if cached, ok := sshHostCache[alias]; ok {
		sshHostCacheMu.RUnlock()
		return cached
	}
	sshHostCacheMu.RUnlock()

	parentCtx := ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(parentCtx, 1500*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "ssh", "-G", alias)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()

	resolved := lower
	if err == nil {
		for _, line := range strings.Split(stdout.String(), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.EqualFold(fields[0], "hostname") {
				if val := strings.ToLower(strings.TrimSpace(fields[1])); val != "" {
					resolved = val
				}
				break
			}
		}
	}

	if parentCtx.Err() == nil {
		sshHostCacheMu.Lock()
		sshHostCache[alias] = resolved
		sshHostCacheMu.Unlock()
	}
	return resolved
}

// RemoteURL returns the configured URL for remote via `git remote get-url <remote>`.
func (r *Repo) RemoteURL(ctx context.Context, remote string) (string, error) {
	remote, err := validateGitArg("remote", remote)
	if err != nil {
		return "", err
	}
	out, err := r.runWithEnv(ctx, []string{"GIT_OPTIONAL_LOCKS=0"}, "remote", "get-url", remote)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ListRemotes parses fetch remote URLs from `git remote -v` into RemoteInfo records.
func (r *Repo) ListRemotes(ctx context.Context) ([]RemoteInfo, error) {
	out, err := r.runWithEnv(ctx, []string{"GIT_OPTIONAL_LOCKS=0"}, "remote", "-v")
	if err != nil {
		return nil, err
	}
	resolve := func(alias string) string {
		return ResolveSSHHostname(ctx, alias)
	}
	seen := make(map[string]bool)
	var remotes []RemoteInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, rest, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		rest = strings.TrimSpace(rest)
		if name == "" || !strings.HasSuffix(rest, "(fetch)") {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		rawURL := strings.TrimSpace(strings.TrimSuffix(rest, "(fetch)"))
		if info, parsed := ParseRemoteURL(name, rawURL, resolve); parsed {
			remotes = append(remotes, info)
		}
	}
	return remotes, nil
}

// PrimaryRemoteInfo returns the preferred valid hosting remote for the repository,
// preferring DefaultRemote(ctx), then "origin", then "upstream", then the first valid remote.
func (r *Repo) PrimaryRemoteInfo(ctx context.Context) (RemoteInfo, error) {
	remotes, err := r.ListRemotes(ctx)
	if err != nil {
		return RemoteInfo{}, err
	}
	if len(remotes) == 0 {
		return RemoteInfo{}, fmt.Errorf("no supported git remote found")
	}
	findByName := func(target string) (RemoteInfo, bool) {
		for _, rem := range remotes {
			if rem.Name == target {
				return rem, true
			}
		}
		return RemoteInfo{}, false
	}
	if def := strings.TrimSpace(r.DefaultRemote(ctx)); def != "" {
		if rem, ok := findByName(def); ok {
			return rem, nil
		}
	}
	if rem, ok := findByName("origin"); ok {
		return rem, nil
	}
	if rem, ok := findByName("upstream"); ok {
		return rem, nil
	}
	return remotes[0], nil
}
