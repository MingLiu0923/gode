package pr

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"gode/internal/secrets"
)

// KeychainService is the OS keychain namespace used for Git / PR credentials.
const KeychainService = "com.banmashushu.gode.git"

// ErrUnauthenticated is returned when no valid authentication token can be resolved.
var ErrUnauthenticated = errors.New("unauthenticated")

const (
	defaultAuthCacheTTL         = 5 * time.Minute
	defaultAuthNegativeCacheTTL = 15 * time.Second
	defaultGHCommandTimeout     = 2 * time.Second
)

// HostAuthConfig holds host/owner-scoped authentication settings decoupled from
// internal/config.
type HostAuthConfig struct {
	Provider    string
	Host        string
	OwnerFilter string
	APIBaseURL  string
	TokenRef    string
}

// TokenResult describes the outcome of resolving a token for a target host/owner.
type TokenResult struct {
	Token      string
	Source     string // "settings", "gh", "env", "none"
	APIBaseURL string
}

type cachedToken struct {
	res       TokenResult
	err       error
	expiresAt time.Time
}

// AuthResolver resolves GitHub / GHE authentication tokens using the following
// precedence order:
//  1. Most-specific matching HostAuthConfig (host/alias + owner > hostAlias > host)
//  2. `gh auth token` CLI (multi-account --user attempt when hostAlias & owner are set)
//  3. Environment variables (GH_TOKEN / GITHUB_TOKEN, plus GH_ENTERPRISE_TOKEN for GHE)
//
// Results are cached in a thread-safe TTL cache.
type AuthResolver struct {
	mu      sync.RWMutex
	configs []HostAuthConfig
	cache   map[string]cachedToken

	// CacheTTL controls how long positive token resolutions stay cached.
	// Defaults to 5 minutes when <= 0.
	CacheTTL time.Duration
	// NegativeCacheTTL controls how long "none" resolutions stay cached.
	// Defaults to min(15s, CacheTTL) when <= 0.
	NegativeCacheTTL time.Duration

	// Injectable dependencies for deterministic testing.
	RunGH         func(ctx context.Context, args ...string) (string, error)
	LookupEnv     func(string) string
	ResolveSecret func(ref string) (string, error)
	Now           func() time.Time
}

// NewAuthResolver creates an AuthResolver with sensible production defaults.
func NewAuthResolver(configs []HostAuthConfig) *AuthResolver {
	cp := make([]HostAuthConfig, len(configs))
	copy(cp, configs)
	return &AuthResolver{
		configs:  cp,
		cache:    make(map[string]cachedToken),
		CacheTTL: defaultAuthCacheTTL,
		RunGH:    defaultRunGH,
		LookupEnv: func(k string) string {
			return os.Getenv(k)
		},
		ResolveSecret: func(ref string) (string, error) {
			return secrets.Resolve(KeychainService, ref)
		},
		Now: time.Now,
	}
}

// UpdateConfigs replaces the configured host auth entries and invalidates cached tokens.
func (r *AuthResolver) UpdateConfigs(configs []HostAuthConfig) {
	cp := make([]HostAuthConfig, len(configs))
	copy(cp, configs)
	r.mu.Lock()
	r.configs = cp
	r.cache = make(map[string]cachedToken)
	r.mu.Unlock()
}

// ClearCache clears all cached token resolution entries.
func (r *AuthResolver) ClearCache() {
	r.mu.Lock()
	r.cache = make(map[string]cachedToken)
	r.mu.Unlock()
}

// ResolveForRepo is a convenience wrapper around Resolve using fields from RepoRef.
func (r *AuthResolver) ResolveForRepo(ctx context.Context, repo RepoRef) (TokenResult, error) {
	return r.Resolve(ctx, repo.Host, repo.HostAlias, repo.Owner)
}

// Resolve locates a token and optional custom API base URL for (host, hostAlias, owner).
func (r *AuthResolver) Resolve(ctx context.Context, host, hostAlias, owner string) (TokenResult, error) {
	normHost := normalizeHost(host)
	if normHost == "" {
		normHost = "github.com"
	}
	normAlias := normalizeHost(hostAlias)
	normOwner := strings.TrimSpace(owner)
	cacheKey := strings.ToLower(normHost) + "\x00" + strings.ToLower(normAlias) + "\x00" + strings.ToLower(normOwner)

	now := r.now()

	r.mu.RLock()
	if entry, ok := r.cache[cacheKey]; ok && now.Before(entry.expiresAt) {
		r.mu.RUnlock()
		return entry.res, entry.err
	}
	configs := make([]HostAuthConfig, len(r.configs))
	copy(configs, r.configs)
	r.mu.RUnlock()

	res, err := r.resolveUncached(ctx, configs, normHost, normAlias, normOwner)

	ttl := r.positiveTTL()
	if res.Source == "none" {
		ttl = r.negativeTTL(ttl)
	}
	r.mu.Lock()
	if r.cache == nil {
		r.cache = make(map[string]cachedToken)
	}
	r.cache[cacheKey] = cachedToken{
		res:       res,
		err:       err,
		expiresAt: r.now().Add(ttl),
	}
	r.mu.Unlock()
	return res, err
}

func (r *AuthResolver) resolveUncached(ctx context.Context, configs []HostAuthConfig, host, hostAlias, owner string) (TokenResult, error) {
	matched := matchHostConfigs(configs, host, hostAlias, owner)

	var (
		matchedAPIBase string
		settingsErr    error
	)
	resolveSecret := r.ResolveSecret
	if resolveSecret == nil {
		resolveSecret = func(ref string) (string, error) {
			return secrets.Resolve(KeychainService, ref)
		}
	}

	// 1. Settings HostAuthConfig (ordered from most specific to least specific).
	for _, cfg := range matched {
		apiBase := strings.TrimSpace(cfg.APIBaseURL)
		if matchedAPIBase == "" && apiBase != "" {
			matchedAPIBase = apiBase
		}
		ref := strings.TrimSpace(cfg.TokenRef)
		if ref == "" {
			continue
		}
		tok, err := resolveSecret(ref)
		if err != nil {
			if settingsErr == nil {
				settingsErr = err
			}
			continue
		}
		tok = strings.TrimSpace(tok)
		if tok != "" {
			useBase := apiBase
			if useBase == "" {
				useBase = matchedAPIBase
			}
			return TokenResult{
				Token:      tok,
				Source:     "settings",
				APIBaseURL: useBase,
			}, nil
		}
	}

	// 2. `gh auth token` CLI.
	runGH := r.RunGH
	if runGH == nil {
		runGH = defaultRunGH
	}
	if tok := r.tryGHAuthToken(ctx, runGH, host, hostAlias, owner); tok != "" {
		return TokenResult{
			Token:      tok,
			Source:     "gh",
			APIBaseURL: matchedAPIBase,
		}, nil
	}

	// 3. Environment variables.
	lookupEnv := r.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	envOrder := []string{"GH_TOKEN", "GITHUB_TOKEN"}
	if !strings.EqualFold(host, "github.com") {
		envOrder = []string{"GH_ENTERPRISE_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"}
	}
	for _, key := range envOrder {
		if val := strings.TrimSpace(lookupEnv(key)); val != "" {
			return TokenResult{
				Token:      val,
				Source:     "env",
				APIBaseURL: matchedAPIBase,
			}, nil
		}
	}

	return TokenResult{
		Token:      "",
		Source:     "none",
		APIBaseURL: matchedAPIBase,
	}, settingsErr
}

func (r *AuthResolver) tryGHAuthToken(ctx context.Context, runGH func(context.Context, ...string) (string, error), host, hostAlias, owner string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	runWithTimeout := func(args ...string) string {
		tctx, cancel := context.WithTimeout(ctx, defaultGHCommandTimeout)
		defer cancel()
		out, err := runGH(tctx, args...)
		if err != nil {
			return ""
		}
		return firstNonEmptyLine(out)
	}

	// Multi-account SSH alias scenario: try account-specific token first.
	if owner != "" && hostAlias != "" {
		if tok := runWithTimeout("auth", "token", "--hostname", host, "--user", owner); tok != "" {
			return tok
		}
	}
	return runWithTimeout("auth", "token", "--hostname", host)
}

func (r *AuthResolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *AuthResolver) positiveTTL() time.Duration {
	if r.CacheTTL > 0 {
		return r.CacheTTL
	}
	return defaultAuthCacheTTL
}

func (r *AuthResolver) negativeTTL(posTTL time.Duration) time.Duration {
	if r.NegativeCacheTTL > 0 {
		return r.NegativeCacheTTL
	}
	if posTTL < defaultAuthNegativeCacheTTL {
		return posTTL
	}
	return defaultAuthNegativeCacheTTL
}

type scoredHostConfig struct {
	cfg   HostAuthConfig
	score int
	index int
}

func matchHostConfigs(configs []HostAuthConfig, host, hostAlias, owner string) []HostAuthConfig {
	if len(configs) == 0 {
		return nil
	}
	normHost := strings.ToLower(normalizeHost(host))
	if normHost == "" {
		normHost = "github.com"
	}
	normAlias := strings.ToLower(normalizeHost(hostAlias))
	normOwner := strings.ToLower(strings.TrimSpace(owner))

	var scored []scoredHostConfig
	for i, cfg := range configs {
		if p := strings.TrimSpace(cfg.Provider); p != "" && !strings.EqualFold(p, "github") {
			continue
		}
		cfgHost := strings.ToLower(normalizeHost(cfg.Host))
		if cfgHost == "" {
			cfgHost = "github.com"
		}
		cfgOwner := strings.ToLower(strings.TrimSpace(cfg.OwnerFilter))

		aliasMatch := normAlias != "" && normAlias != normHost && cfgHost == normAlias
		hostMatch := cfgHost == normHost
		if !aliasMatch && !hostMatch {
			continue
		}

		ownerMatch := false
		if cfgOwner != "" {
			if normOwner == "" || cfgOwner != normOwner {
				continue
			}
			ownerMatch = true
		}

		score := 0
		switch {
		case aliasMatch && ownerMatch:
			score = 4
		case hostMatch && ownerMatch:
			score = 3
		case aliasMatch:
			score = 2
		case hostMatch:
			score = 1
		}
		scored = append(scored, scoredHostConfig{cfg: cfg, score: score, index: i})
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].index < scored[j].index
	})

	out := make([]HostAuthConfig, len(scored))
	for i, s := range scored {
		out[i] = s.cfg
	}
	return out
}

// GitHubEndpoints derives the REST base URL and GraphQL URL for a GitHub or
// GitHub Enterprise host, honoring an explicit customAPIBase when set.
func GitHubEndpoints(host, customAPIBase string) (restBase, graphqlURL string) {
	if base := strings.TrimRight(strings.TrimSpace(customAPIBase), "/"); base != "" {
		lower := strings.ToLower(base)
		switch {
		case strings.HasSuffix(lower, "/api/v3"):
			prefix := base[:len(base)-len("/api/v3")]
			return base, prefix + "/api/graphql"
		case strings.HasSuffix(lower, "/v3"):
			prefix := base[:len(base)-len("/v3")]
			return base, prefix + "/graphql"
		case strings.HasSuffix(lower, "/graphql"):
			prefix := base[:len(base)-len("/graphql")]
			return prefix, base
		default:
			return base, base + "/graphql"
		}
	}

	h := normalizeHost(host)
	if h == "" || strings.EqualFold(h, "github.com") || strings.EqualFold(h, "api.github.com") {
		return "https://api.github.com", "https://api.github.com/graphql"
	}
	return "https://" + h + "/api/v3", "https://" + h + "/api/graphql"
}

func normalizeHost(host string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "https://")
	h = strings.TrimPrefix(h, "http://")
	if idx := strings.IndexByte(h, '/'); idx >= 0 {
		h = h[:idx]
	}
	return strings.TrimSpace(h)
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func defaultRunGH(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(stdout.String()), nil
}
