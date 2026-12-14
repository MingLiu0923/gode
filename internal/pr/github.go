package pr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	defaultGitHubHTTPTimeout = 25 * time.Second
	defaultViewerCacheTTL    = 10 * time.Minute
	defaultPRListLimit       = 40
	maxPRListLimit           = 100
	maxCheckLogTailBytes     = 128 * 1024
	maxCheckLogReadBytes     = 16 * 1024 * 1024
	maxFilePages             = 3
)

var _ Provider = (*GitHubProvider)(nil)

var (
	actionsJobIDPattern = regexp.MustCompile(`/actions/runs/\d+/job/(\d+)|/job/(\d+)`)
	linkNextPattern     = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)
)

type cachedViewer struct {
	user      User
	expiresAt time.Time
}

// GitHubProvider implements Provider against GitHub.com and GitHub Enterprise
// using pure Go net/http (GraphQL v4 + REST v3).
type GitHubProvider struct {
	auth            *AuthResolver
	httpClient      *http.Client
	baseURLOverride string

	mu          sync.RWMutex
	defaultRepo RepoRef
	viewerCache map[string]cachedViewer
}

// NewGitHubProvider constructs a GitHubProvider with default 25s HTTP timeout.
func NewGitHubProvider(auth *AuthResolver) *GitHubProvider {
	return NewGitHubProviderWithClient(auth, nil, "")
}

// NewGitHubProviderWithClient constructs a GitHubProvider with injectable
// http.Client and optional baseURLOverride (e.g., an httptest.Server URL).
func NewGitHubProviderWithClient(auth *AuthResolver, client *http.Client, baseURLOverride string) *GitHubProvider {
	if auth == nil {
		auth = NewAuthResolver(nil)
	}
	if client == nil {
		client = &http.Client{Timeout: defaultGitHubHTTPTimeout}
	}
	return &GitHubProvider{
		auth:            auth,
		httpClient:      client,
		baseURLOverride: strings.TrimRight(strings.TrimSpace(baseURLOverride), "/"),
		viewerCache:     make(map[string]cachedViewer),
	}
}

// Name returns the provider identifier.
func (g *GitHubProvider) Name() string {
	return "github"
}

// SetDefaultRepo sets the default repository context used by Viewer(ctx) and
// AuthStatus(ctx) when called without an explicit RepoRef.
func (g *GitHubProvider) SetDefaultRepo(repo RepoRef) {
	g.mu.Lock()
	g.defaultRepo = repo
	g.mu.Unlock()
}

// ClearCache clears both the underlying AuthResolver cache and the cached viewer identities.
func (g *GitHubProvider) ClearCache() {
	if g.auth != nil {
		g.auth.ClearCache()
	}
	g.mu.Lock()
	g.viewerCache = make(map[string]cachedViewer)
	g.mu.Unlock()
}

func (g *GitHubProvider) getDefaultRepo() RepoRef {
	g.mu.RLock()
	repo := g.defaultRepo
	g.mu.RUnlock()
	if strings.TrimSpace(repo.Host) == "" {
		repo.Host = "github.com"
	}
	return repo
}

// Viewer returns the authenticated GitHub user for the provider's default host,
// caching results per (endpoint, token).
func (g *GitHubProvider) Viewer(ctx context.Context) (User, error) {
	return g.ViewerFor(ctx, g.getDefaultRepo())
}

// ViewerFor returns the authenticated GitHub user for the target repository's host/owner.
func (g *GitHubProvider) ViewerFor(ctx context.Context, repo RepoRef) (User, error) {
	tok, restBase, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return User{}, err
	}
	return g.fetchViewerCached(ctx, tok.Token, restBase, graphqlURL)
}

// AuthStatus returns the authentication state for the provider's default host.
func (g *GitHubProvider) AuthStatus(ctx context.Context) AuthStatus {
	return g.AuthStatusFor(ctx, g.getDefaultRepo())
}

// AuthStatusFor returns the authentication state for a specific repository context.
func (g *GitHubProvider) AuthStatusFor(ctx context.Context, repo RepoRef) AuthStatus {
	host := normalizeHost(repo.Host)
	if host == "" {
		host = "github.com"
	}
	tok, resolveErr := g.auth.Resolve(ctx, host, repo.HostAlias, repo.Owner)
	restBase, graphqlURL := g.endpoints(host, tok.APIBaseURL)
	status := AuthStatus{
		Source:     tok.Source,
		Host:       host,
		APIBaseURL: restBase,
	}
	if tok.Token == "" {
		if resolveErr != nil {
			status.Error = resolveErr.Error()
		} else {
			status.Error = "未检测到 GitHub Token（可在设置中配置、运行 gh auth login 或设置 GH_TOKEN）"
		}
		return status
	}
	user, err := g.fetchViewerCached(ctx, tok.Token, restBase, graphqlURL)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	status.Authenticated = true
	status.User = user
	return status
}

func (g *GitHubProvider) fetchViewerCached(ctx context.Context, token, restBase, graphqlURL string) (User, error) {
	key := viewerCacheKey(restBase, token)
	now := time.Now()

	g.mu.RLock()
	if entry, ok := g.viewerCache[key]; ok && now.Before(entry.expiresAt) {
		g.mu.RUnlock()
		return entry.user, nil
	}
	g.mu.RUnlock()

	const query = `query { viewer { login name avatarUrl } }`
	var resp struct {
		Viewer struct {
			Login     string `json:"login"`
			Name      string `json:"name"`
			AvatarURL string `json:"avatarUrl"`
		} `json:"viewer"`
	}
	if err := g.doGraphQL(ctx, graphqlURL, token, query, nil, &resp); err != nil {
		return User{}, err
	}
	u := User{
		Login:     resp.Viewer.Login,
		Name:      resp.Viewer.Name,
		AvatarURL: resp.Viewer.AvatarURL,
	}
	g.mu.Lock()
	if g.viewerCache == nil {
		g.viewerCache = make(map[string]cachedViewer)
	}
	g.viewerCache[key] = cachedViewer{
		user:      u,
		expiresAt: time.Now().Add(defaultViewerCacheTTL),
	}
	g.mu.Unlock()
	return u, nil
}

// ListPRs fetches Pull Requests for repo in a single GraphQL query and applies
// local filters from opts.
func (g *GitHubProvider) ListPRs(ctx context.Context, repo RepoRef, opts ListOptions) ([]PullRequest, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	tok, restBase, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = defaultPRListLimit
	}
	if limit > maxPRListLimit {
		limit = maxPRListLimit
	}

	states := graphqlStatesForFilter(opts.State)

	const query = `query ListPRs($owner: String!, $repo: String!, $first: Int!, $states: [PullRequestState!]) {
  viewer {
    login
    name
    avatarUrl
  }
  repository(owner: $owner, name: $repo) {
    pullRequests(first: $first, states: $states, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        id
        number
        title
        body
        state
        isDraft
        url
        createdAt
        updatedAt
        mergedAt
        headRefName
        headRefOid
        headRepositoryOwner { login }
        baseRefName
        baseRefOid
        additions
        deletions
        changedFiles
        mergeable
        reviewDecision
        author {
          login
          avatarUrl
          ... on User { name }
        }
        labels(first: 20) {
          nodes { name color }
        }
        reviewRequests(first: 20) {
          nodes {
            requestedReviewer {
              __typename
              ... on User { login name avatarUrl }
              ... on Team { name slug }
            }
          }
        }
        latestReviews(first: 20) {
          nodes {
            state
            author {
              login
              avatarUrl
              ... on User { name }
            }
          }
        }
        comments { totalCount }
        reviewThreads { totalCount }
        commits(last: 1) {
          nodes {
            commit {
              statusCheckRollup {
                contexts(first: 100) {
                  nodes {
                    __typename
                    ... on CheckRun { status conclusion }
                    ... on StatusContext { state }
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}`

	vars := map[string]any{
		"owner":  repo.Owner,
		"repo":   repo.Repo,
		"first":  limit,
		"states": states,
	}

	var data struct {
		Viewer     gqlActor `json:"viewer"`
		Repository *struct {
			PullRequests struct {
				Nodes []gqlPRSummary `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	}
	if err := g.doGraphQL(ctx, graphqlURL, tok.Token, query, vars, &data); err != nil {
		return nil, err
	}
	if data.Viewer.Login != "" {
		g.cacheViewer(restBase, tok.Token, data.Viewer.toUser())
	}
	if data.Repository == nil {
		return nil, fmt.Errorf("未找到仓库 %s/%s（请确认仓库名称及 Token 权限）", repo.Owner, repo.Repo)
	}

	viewerLogin := data.Viewer.Login
	result := make([]PullRequest, 0, len(data.Repository.PullRequests.Nodes))
	for _, node := range data.Repository.PullRequests.Nodes {
		item := node.toPullRequest(viewerLogin)
		if !matchesListOptions(item, opts) {
			continue
		}
		result = append(result, item)
	}
	return result, nil
}

// FindBranchPR finds the currently open Pull Request whose head branch matches
// headBranch in a single fast GraphQL query.
func (g *GitHubProvider) FindBranchPR(ctx context.Context, repo RepoRef, headBranch string) (*PullRequest, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	headBranch = strings.TrimSpace(headBranch)
	if headBranch == "" {
		return nil, nil
	}
	tok, restBase, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	const query = `query FindBranchPR($owner: String!, $repo: String!, $head: String!) {
  viewer {
    login
    name
    avatarUrl
  }
  repository(owner: $owner, name: $repo) {
    pullRequests(headRefName: $head, states: [OPEN], first: 5, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        id
        number
        title
        body
        state
        isDraft
        url
        createdAt
        updatedAt
        mergedAt
        headRefName
        headRefOid
        headRepositoryOwner { login }
        baseRefName
        baseRefOid
        additions
        deletions
        changedFiles
        mergeable
        reviewDecision
        author {
          login
          avatarUrl
          ... on User { name }
        }
        labels(first: 20) {
          nodes { name color }
        }
        reviewRequests(first: 20) {
          nodes {
            requestedReviewer {
              __typename
              ... on User { login name avatarUrl }
              ... on Team { name slug }
            }
          }
        }
        latestReviews(first: 20) {
          nodes {
            state
            author {
              login
              avatarUrl
              ... on User { name }
            }
          }
        }
        comments { totalCount }
        reviewThreads { totalCount }
        commits(last: 1) {
          nodes {
            commit {
              statusCheckRollup {
                contexts(first: 100) {
                  nodes {
                    __typename
                    ... on CheckRun { status conclusion }
                    ... on StatusContext { state }
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}`

	vars := map[string]any{
		"owner": repo.Owner,
		"repo":  repo.Repo,
		"head":  headBranch,
	}

	var data struct {
		Viewer     gqlActor `json:"viewer"`
		Repository *struct {
			PullRequests struct {
				Nodes []gqlPRSummary `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	}
	if err := g.doGraphQL(ctx, graphqlURL, tok.Token, query, vars, &data); err != nil {
		return nil, err
	}
	if data.Viewer.Login != "" {
		g.cacheViewer(restBase, tok.Token, data.Viewer.toUser())
	}
	if data.Repository == nil || len(data.Repository.PullRequests.Nodes) == 0 {
		return nil, nil
	}

	nodes := data.Repository.PullRequests.Nodes
	chosen := nodes[0]
	for _, n := range nodes {
		if n.HeadRepositoryOwner != nil && strings.EqualFold(n.HeadRepositoryOwner.Login, repo.Owner) {
			chosen = n
			break
		}
	}
	pr := chosen.toPullRequest(data.Viewer.Login)
	return &pr, nil
}

// GetPRDetail fetches full Pull Request details (metadata, commits, review
// threads, timeline comments/reviews, CI checks) via GraphQL in parallel with
// REST file patches.
func (g *GitHubProvider) GetPRDetail(ctx context.Context, repo RepoRef, number int) (*PRDetail, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, errors.New("PR 编号必须大于 0")
	}
	tok, restBase, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	var (
		wg        sync.WaitGroup
		gqlDetail *PRDetail
		gqlErr    error
		restFiles []PRFile
		restErr   error
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		gqlDetail, gqlErr = g.fetchPRDetailGraphQL(ctx, restBase, graphqlURL, tok.Token, repo, number)
	}()
	go func() {
		defer wg.Done()
		restFiles, restErr = g.fetchPRFilesREST(ctx, restBase, tok.Token, repo, number)
	}()
	wg.Wait()

	if gqlErr != nil {
		return nil, gqlErr
	}
	if restErr != nil {
		return nil, restErr
	}
	gqlDetail.Files = restFiles
	return gqlDetail, nil
}

func (g *GitHubProvider) fetchPRDetailGraphQL(ctx context.Context, restBase, graphqlURL, token string, repo RepoRef, number int) (*PRDetail, error) {
	const query = `query GetPRDetail($owner: String!, $repo: String!, $number: Int!) {
  viewer {
    login
    name
    avatarUrl
  }
  repository(owner: $owner, name: $repo) {
    pullRequest(number: $number) {
      id
      number
      title
      body
      state
      isDraft
      url
      createdAt
      updatedAt
      mergedAt
      headRefName
      headRefOid
      headRepositoryOwner { login }
      baseRefName
      baseRefOid
      additions
      deletions
      changedFiles
      mergeable
      reviewDecision
      author {
        login
        avatarUrl
        ... on User { name }
      }
      labels(first: 20) {
        nodes { name color }
      }
      reviewRequests(first: 20) {
        nodes {
          requestedReviewer {
            __typename
            ... on User { login name avatarUrl }
            ... on Team { name slug }
          }
        }
      }
      latestReviews(first: 20) {
        nodes {
          state
          author {
            login
            avatarUrl
            ... on User { name }
          }
        }
      }
      commits(first: 100) {
        nodes {
          commit {
            oid
            abbreviatedOid
            message
            authoredDate
            additions
            deletions
            author {
              name
              user { login }
            }
          }
        }
      }
      headCommit: commits(last: 1) {
        nodes {
          commit {
            statusCheckRollup {
              contexts(first: 100) {
                nodes {
                  __typename
                  ... on CheckRun {
                    id
                    databaseId
                    name
                    status
                    conclusion
                    startedAt
                    completedAt
                    detailsUrl
                    title
                    summary
                    text
                  }
                  ... on StatusContext {
                    id
                    context
                    state
                    description
                    targetUrl
                    createdAt
                  }
                }
              }
            }
          }
        }
      }
      reviewThreads(first: 100) {
        totalCount
        nodes {
          id
          path
          line
          startLine
          originalLine
          diffSide
          isResolved
          isOutdated
          comments(first: 50) {
            nodes {
              id
              databaseId
              body
              createdAt
              updatedAt
              url
              state
              pullRequestReview {
                id
                state
              }
              author {
                login
                avatarUrl
                ... on User { name }
              }
            }
          }
        }
      }
      comments(first: 100) {
        totalCount
        nodes {
          id
          databaseId
          body
          createdAt
          updatedAt
          url
          author {
            login
            avatarUrl
            ... on User { name }
          }
        }
      }
      reviews(first: 100) {
        nodes {
          id
          databaseId
          state
          body
          createdAt
          updatedAt
          submittedAt
          url
          author {
            login
            avatarUrl
            ... on User { name }
          }
        }
      }
    }
  }
}`

	vars := map[string]any{
		"owner":  repo.Owner,
		"repo":   repo.Repo,
		"number": number,
	}

	var data struct {
		Viewer     gqlActor `json:"viewer"`
		Repository *struct {
			PullRequest *gqlPRDetailNode `json:"pullRequest"`
		} `json:"repository"`
	}
	if err := g.doGraphQL(ctx, graphqlURL, token, query, vars, &data); err != nil {
		return nil, err
	}
	if data.Viewer.Login != "" {
		g.cacheViewer(restBase, token, data.Viewer.toUser())
	}
	if data.Repository == nil || data.Repository.PullRequest == nil {
		return nil, fmt.Errorf("未找到 PR #%d (%s/%s)", number, repo.Owner, repo.Repo)
	}

	node := data.Repository.PullRequest
	viewerLogin := data.Viewer.Login

	prSummary := node.gqlPRSummary.toPullRequest(viewerLogin)

	// Commits
	commits := make([]PRCommit, 0, len(node.CommitsList.Nodes))
	for _, cn := range node.CommitsList.Nodes {
		c := cn.Commit
		short := c.AbbreviatedOid
		if short == "" && len(c.Oid) >= 7 {
			short = c.Oid[:7]
		}
		authorName := strings.TrimSpace(c.Author.Name)
		if authorName == "" && c.Author.User != nil {
			authorName = strings.TrimSpace(c.Author.User.Login)
		}
		commits = append(commits, PRCommit{
			SHA:        c.Oid,
			ShortSHA:   short,
			Message:    c.Message,
			Author:     authorName,
			AuthoredAt: c.AuthoredDate,
			Additions:  c.Additions,
			Deletions:  c.Deletions,
		})
	}

	// Checks from headCommit (fallback to last commit in CommitsList if headCommit omitted).
	var checks []CheckRun
	var checkNodes []gqlCheckContextNode
	if len(node.HeadCommit.Nodes) > 0 && node.HeadCommit.Nodes[0].Commit.StatusCheckRollup != nil {
		checkNodes = node.HeadCommit.Nodes[0].Commit.StatusCheckRollup.Contexts.Nodes
	} else if len(node.Commits.Nodes) > 0 && node.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
		checkNodes = node.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts.Nodes
	}
	var checksSummary ChecksSummary
	for _, cn := range checkNodes {
		cr := cn.toCheckRun()
		checks = append(checks, cr)
		accumulateCheckSummary(&checksSummary, cn.Typename, cn.Status, cn.Conclusion, cn.State)
	}
	prSummary.ChecksSummary = checksSummary

	// Review threads + detect pending review ID.
	var pendingReviewID string
	threads := make([]ReviewThread, 0, len(node.ReviewThreadsDetail.Nodes))
	for _, tn := range node.ReviewThreadsDetail.Nodes {
		rt := ReviewThread{
			ID:           tn.ID,
			Path:         tn.Path,
			Line:         tn.Line,
			StartLine:    tn.StartLine,
			OriginalLine: tn.OriginalLine,
			Side:         normalizeDiffSide(tn.DiffSide),
			IsResolved:   tn.IsResolved,
			IsOutdated:   tn.IsOutdated,
			Comments:     make([]Comment, 0, len(tn.Comments.Nodes)),
		}
		for _, cm := range tn.Comments.Nodes {
			isPending := strings.EqualFold(cm.State, "PENDING") ||
				(cm.PullRequestReview != nil && strings.EqualFold(cm.PullRequestReview.State, "PENDING"))
			if isPending {
				rt.IsPending = true
				if cm.PullRequestReview != nil && cm.PullRequestReview.ID != "" {
					rt.ReviewID = cm.PullRequestReview.ID
					if pendingReviewID == "" {
						pendingReviewID = cm.PullRequestReview.ID
					}
				}
			}
			rt.Comments = append(rt.Comments, Comment{
				ID:         cm.ID,
				DatabaseID: cm.DatabaseID,
				Author:     cm.Author.toUser(),
				Body:       cm.Body,
				CreatedAt:  parseGitHubTime(cm.CreatedAt),
				UpdatedAt:  parseGitHubTime(cm.UpdatedAt),
				IsPending:  isPending,
				URL:        cm.URL,
			})
		}
		threads = append(threads, rt)
	}

	// Timeline: issue comments + non-empty review summaries.
	timeline := make([]Comment, 0, len(node.CommentsDetail.Nodes)+len(node.Reviews.Nodes))
	for _, cm := range node.CommentsDetail.Nodes {
		timeline = append(timeline, Comment{
			ID:         cm.ID,
			DatabaseID: cm.DatabaseID,
			Author:     cm.Author.toUser(),
			Body:       cm.Body,
			CreatedAt:  parseGitHubTime(cm.CreatedAt),
			UpdatedAt:  parseGitHubTime(cm.UpdatedAt),
			URL:        cm.URL,
		})
	}
	for _, rv := range node.Reviews.Nodes {
		if strings.EqualFold(rv.State, "PENDING") {
			if pendingReviewID == "" && (viewerLogin == "" || strings.EqualFold(rv.Author.Login, viewerLogin)) {
				pendingReviewID = rv.ID
			}
			continue
		}
		if strings.TrimSpace(rv.Body) == "" {
			continue
		}
		ts := rv.SubmittedAt
		if ts == "" {
			ts = rv.CreatedAt
		}
		timeline = append(timeline, Comment{
			ID:         rv.ID,
			DatabaseID: rv.DatabaseID,
			Author:     rv.Author.toUser(),
			Body:       rv.Body,
			CreatedAt:  parseGitHubTime(ts),
			UpdatedAt:  parseGitHubTime(rv.UpdatedAt),
			URL:        rv.URL,
		})
	}
	sort.SliceStable(timeline, func(i, j int) bool {
		return timeline[i].CreatedAt.Before(timeline[j].CreatedAt)
	})

	prSummary.CommentCount = node.CommentsDetail.TotalCount + node.ReviewThreadsDetail.TotalCount

	return &PRDetail{
		PR:              prSummary,
		Commits:         commits,
		Threads:         threads,
		Timeline:        timeline,
		Checks:          checks,
		PendingReviewID: pendingReviewID,
	}, nil
}

func (g *GitHubProvider) fetchPRFilesREST(ctx context.Context, restBase, token string, repo RepoRef, number int) ([]PRFile, error) {
	nextURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/files?per_page=100",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number)

	var all []PRFile
	for page := 0; page < maxFilePages && nextURL != ""; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, nextURL, nil)
		if err != nil {
			return nil, err
		}
		setGitHubHeaders(req, token, false)

		resp, err := g.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("获取 PR 文件列表失败: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, formatGitHubHTTPError(resp.StatusCode, resp.Header, body)
		}

		var items []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
			Status           string `json:"status"`
			Additions        int    `json:"additions"`
			Deletions        int    `json:"deletions"`
			Patch            string `json:"patch"`
		}
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, fmt.Errorf("解析 PR 文件列表失败: %w", err)
		}
		for _, f := range items {
			all = append(all, PRFile{
				Path:         f.Filename,
				PreviousPath: f.PreviousFilename,
				Status:       f.Status,
				Additions:    f.Additions,
				Deletions:    f.Deletions,
				Patch:        f.Patch,
			})
		}

		nextURL = parseNextLink(resp.Header.Get("Link"))
	}
	return all, nil
}

// GetCheckLog downloads GitHub Actions job logs when check.JobID > 0 (following
// redirects safely with Authorization stripped across hosts and truncating large
// logs to the last 128KB), falling back cleanly to check.Summary + DetailsURL.
func (g *GitHubProvider) GetCheckLog(ctx context.Context, repo RepoRef, check CheckRun) (string, error) {
	if err := validateRepoRef(repo); err != nil {
		return "", err
	}

	jobID := check.JobID
	if jobID <= 0 {
		jobID = extractActionsJobID(check.DetailsURL)
	}
	if jobID <= 0 {
		return formatCheckFallback(check), nil
	}

	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return "", err
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/jobs/%d/logs",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), jobID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	setGitHubHeaders(req, tok.Token, false)

	// Build a derived HTTP client sharing Transport/Timeout that strips
	// Authorization whenever a 302 redirect crosses to a different host (e.g.
	// GitHub Actions log storage with signed query params).
	client := &http.Client{
		Transport: g.httpClient.Transport,
		Timeout:   g.httpClient.Timeout,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if len(via) > 0 && !strings.EqualFold(nextReq.URL.Host, via[0].URL.Host) {
				nextReq.Header.Del("Authorization")
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		if fb := formatCheckFallback(check); fb != "" {
			return fb, nil
		}
		return "", fmt.Errorf("获取 Check 日志失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		// For 404/410/403 (e.g. expired logs or non-Actions check), gracefully fall back to Summary/DetailsURL if available.
		if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusForbidden) &&
			(strings.TrimSpace(check.Summary) != "" || strings.TrimSpace(check.DetailsURL) != "") {
			return formatCheckFallback(check), nil
		}
		return "", formatGitHubHTTPError(resp.StatusCode, resp.Header, body)
	}

	text, truncated, err := readLogTail(resp.Body, maxCheckLogTailBytes, maxCheckLogReadBytes)
	if err != nil {
		return "", fmt.Errorf("读取 Check 日志失败: %w", err)
	}
	if strings.TrimSpace(text) == "" {
		return formatCheckFallback(check), nil
	}
	if truncated {
		return "... [日志过长，已截断并仅保留末尾 128KB]\n" + text, nil
	}
	return text, nil
}

// CreatePR creates a new Pull Request via REST POST /repos/{owner}/{repo}/pulls.
func (g *GitHubProvider) CreatePR(ctx context.Context, repo RepoRef, p CreatePRParams) (*PullRequest, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Title) == "" {
		return nil, errors.New("PR 标题不能为空")
	}
	if strings.TrimSpace(p.Head) == "" || strings.TrimSpace(p.Base) == "" {
		return nil, errors.New("PR 源分支 (head) 和目标分支 (base) 不能为空")
	}
	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"title": strings.TrimSpace(p.Title),
		"body":  p.Body,
		"head":  strings.TrimSpace(p.Head),
		"base":  strings.TrimSpace(p.Base),
		"draft": p.Draft,
	}
	if p.MaintainerCanModify != nil {
		payload["maintainer_can_modify"] = *p.MaintainerCanModify
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo))

	var resp restPRResponse
	if err := g.doRESTJSON(ctx, http.MethodPost, endpoint, tok.Token, payload, &resp); err != nil {
		return nil, err
	}
	pr := resp.toPullRequest()
	return &pr, nil
}

// AddComment posts a general timeline comment on a PR via REST
// POST /repos/{owner}/{repo}/issues/{number}/comments.
func (g *GitHubProvider) AddComment(ctx context.Context, repo RepoRef, prNumber int, _ string, body string) (*Comment, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	if prNumber <= 0 {
		return nil, errors.New("PR 编号必须大于 0")
	}
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("评论内容不能为空")
	}
	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), prNumber)

	var resp restCommentResponse
	if err := g.doRESTJSON(ctx, http.MethodPost, endpoint, tok.Token, map[string]any{"body": body}, &resp); err != nil {
		return nil, err
	}
	c := resp.toComment()
	return &c, nil
}

// ReplyToThread replies to an inline review thread using GraphQL
// addPullRequestReviewThreadReply, falling back to REST
// POST /repos/{owner}/{repo}/pulls/{number}/comments/{id}/replies when needed.
func (g *GitHubProvider) ReplyToThread(ctx context.Context, repo RepoRef, prNumber int, threadID string, replyToCommentID int64, body string) (*Comment, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("回复内容不能为空")
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" && replyToCommentID <= 0 {
		return nil, errors.New("缺少评论线程 ID 或目标评论 ID")
	}

	tok, restBase, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	var gqlErr error
	if threadID != "" {
		const mutation = `mutation ReplyToThread($threadId: ID!, $body: String!) {
  addPullRequestReviewThreadReply(input: {pullRequestReviewThreadId: $threadId, body: $body}) {
    comment {
      id
      databaseId
      body
      createdAt
      updatedAt
      url
      state
      author {
        login
        avatarUrl
        ... on User { name }
      }
    }
  }
}`
		var data struct {
			Reply struct {
				Comment *gqlCommentNode `json:"comment"`
			} `json:"addPullRequestReviewThreadReply"`
		}
		gqlErr = g.doGraphQL(ctx, graphqlURL, tok.Token, mutation, map[string]any{
			"threadId": threadID,
			"body":     body,
		}, &data)
		if gqlErr == nil && data.Reply.Comment != nil {
			c := data.Reply.Comment.toComment()
			return &c, nil
		}
		if replyToCommentID <= 0 {
			if gqlErr != nil {
				return nil, gqlErr
			}
			return nil, errors.New("回复线程未返回评论对象")
		}
	}

	if prNumber <= 0 {
		if gqlErr != nil {
			return nil, gqlErr
		}
		return nil, errors.New("REST 回退回复需要有效的 PR 编号")
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments/%d/replies",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), prNumber, replyToCommentID)
	var resp restCommentResponse
	if err := g.doRESTJSON(ctx, http.MethodPost, endpoint, tok.Token, map[string]any{"body": body}, &resp); err != nil {
		return nil, err
	}
	c := resp.toComment()
	return &c, nil
}

// AddInlineComment creates either an immediate inline review comment (REST) or
// a PENDING review thread (GraphQL addPullRequestReview + addPullRequestReviewThread).
func (g *GitHubProvider) AddInlineComment(ctx context.Context, repo RepoRef, p AddInlineCommentParams) (*ReviewThread, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Path) == "" {
		return nil, errors.New("行内评论文件路径不能为空")
	}
	if p.Line <= 0 {
		return nil, errors.New("行内评论行号必须大于 0")
	}
	if strings.TrimSpace(p.Body) == "" {
		return nil, errors.New("评论内容不能为空")
	}

	tok, restBase, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	side := normalizeDiffSide(p.Side)
	startSide := side
	if strings.TrimSpace(p.StartSide) != "" {
		startSide = normalizeDiffSide(p.StartSide)
	}

	if !p.AsPending {
		if p.PRNumber <= 0 {
			return nil, errors.New("PR 编号必须大于 0")
		}
		payload := map[string]any{
			"body":      p.Body,
			"commit_id": p.CommitSHA,
			"path":      p.Path,
			"line":      p.Line,
			"side":      side,
		}
		if p.StartLine > 0 && p.StartLine != p.Line {
			payload["start_line"] = p.StartLine
			payload["start_side"] = startSide
		}

		endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments",
			restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), p.PRNumber)
		var resp restReviewCommentResponse
		if err := g.doRESTJSON(ctx, http.MethodPost, endpoint, tok.Token, payload, &resp); err != nil {
			return nil, err
		}
		return &ReviewThread{
			ID:           resp.NodeID,
			Path:         nonEmpty(resp.Path, p.Path),
			Line:         nonZero(resp.Line, p.Line),
			StartLine:    resp.StartLine,
			OriginalLine: resp.OriginalLine,
			Side:         normalizeDiffSide(nonEmpty(resp.Side, side)),
			Comments:     []Comment{resp.toComment()},
		}, nil
	}

	// Pending review path via GraphQL.
	reviewID := strings.TrimSpace(p.PendingReviewID)
	if reviewID == "" {
		prNodeID := strings.TrimSpace(p.PRNodeID)
		if prNodeID == "" {
			if p.PRNumber <= 0 {
				return nil, errors.New("创建 Pending Review 需要 PRNodeID 或 PRNumber")
			}
			prNodeID, err = g.fetchPRNodeID(ctx, graphqlURL, tok.Token, repo, p.PRNumber)
			if err != nil {
				return nil, err
			}
		}
		reviewID, err = g.createPendingReview(ctx, graphqlURL, tok.Token, prNodeID, p.CommitSHA)
		if err != nil {
			return nil, err
		}
	}

	const addThreadMutation = `mutation AddReviewThread($input: AddPullRequestReviewThreadInput!) {
  addPullRequestReviewThread(input: $input) {
    thread {
      id
      path
      line
      startLine
      originalLine
      diffSide
      isResolved
      isOutdated
      comments(first: 10) {
        nodes {
          id
          databaseId
          body
          createdAt
          updatedAt
          url
          state
          author {
            login
            avatarUrl
            ... on User { name }
          }
        }
      }
    }
  }
}`
	input := map[string]any{
		"pullRequestReviewId": reviewID,
		"path":                p.Path,
		"line":                p.Line,
		"side":                side,
		"body":                p.Body,
	}
	if p.StartLine > 0 && p.StartLine != p.Line {
		input["startLine"] = p.StartLine
		input["startSide"] = startSide
	}

	var data struct {
		AddThread struct {
			Thread *gqlThreadNode `json:"thread"`
		} `json:"addPullRequestReviewThread"`
	}
	if err := g.doGraphQL(ctx, graphqlURL, tok.Token, addThreadMutation, map[string]any{"input": input}, &data); err != nil {
		return nil, err
	}
	if data.AddThread.Thread == nil {
		return nil, errors.New("创建 Pending 行内评论失败：未返回线程对象")
	}

	tn := data.AddThread.Thread
	rt := &ReviewThread{
		ID:           tn.ID,
		ReviewID:     reviewID,
		Path:         nonEmpty(tn.Path, p.Path),
		Line:         nonZero(tn.Line, p.Line),
		StartLine:    tn.StartLine,
		OriginalLine: tn.OriginalLine,
		Side:         normalizeDiffSide(nonEmpty(tn.DiffSide, side)),
		IsResolved:   tn.IsResolved,
		IsOutdated:   tn.IsOutdated,
		IsPending:    true,
		Comments:     make([]Comment, 0, len(tn.Comments.Nodes)),
	}
	for _, cm := range tn.Comments.Nodes {
		c := cm.toComment()
		c.IsPending = true
		rt.Comments = append(rt.Comments, c)
	}
	return rt, nil
}

func (g *GitHubProvider) fetchPRNodeID(ctx context.Context, graphqlURL, token string, repo RepoRef, prNumber int) (string, error) {
	const query = `query GetPRNodeID($owner: String!, $repo: String!, $number: Int!) {
  repository(owner: $owner, name: $repo) {
    pullRequest(number: $number) { id }
  }
}`
	var data struct {
		Repository *struct {
			PullRequest *struct {
				ID string `json:"id"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	if err := g.doGraphQL(ctx, graphqlURL, token, query, map[string]any{
		"owner":  repo.Owner,
		"repo":   repo.Repo,
		"number": prNumber,
	}, &data); err != nil {
		return "", err
	}
	if data.Repository == nil || data.Repository.PullRequest == nil || data.Repository.PullRequest.ID == "" {
		return "", fmt.Errorf("未找到 PR #%d 的节点 ID", prNumber)
	}
	return data.Repository.PullRequest.ID, nil
}

func (g *GitHubProvider) createPendingReview(ctx context.Context, graphqlURL, token, prNodeID, commitSHA string) (string, error) {
	const mutation = `mutation CreatePendingReview($input: AddPullRequestReviewInput!) {
  addPullRequestReview(input: $input) {
    pullRequestReview { id state }
  }
}`
	// Omitting "event" creates a PENDING review on GitHub.
	input := map[string]any{
		"pullRequestId": prNodeID,
	}
	if strings.TrimSpace(commitSHA) != "" {
		input["commitOID"] = strings.TrimSpace(commitSHA)
	}
	var data struct {
		AddReview struct {
			Review *struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"pullRequestReview"`
		} `json:"addPullRequestReview"`
	}
	if err := g.doGraphQL(ctx, graphqlURL, token, mutation, map[string]any{"input": input}, &data); err != nil {
		return "", err
	}
	if data.AddReview.Review == nil || data.AddReview.Review.ID == "" {
		return "", errors.New("创建 Pending Review 未返回 review ID")
	}
	return data.AddReview.Review.ID, nil
}

// ResolveThread marks an inline review thread resolved or unresolved via GraphQL.
func (g *GitHubProvider) ResolveThread(ctx context.Context, repo RepoRef, threadID string, resolve bool) error {
	if err := validateRepoRef(repo); err != nil {
		return err
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return errors.New("threadID 不能为空")
	}
	tok, _, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return err
	}

	var mutation string
	if resolve {
		mutation = `mutation ResolveThread($threadId: ID!) {
  resolveReviewThread(input: {threadId: $threadId}) {
    thread { id isResolved }
  }
}`
	} else {
		mutation = `mutation UnresolveThread($threadId: ID!) {
  unresolveReviewThread(input: {threadId: $threadId}) {
    thread { id isResolved }
  }
}`
	}
	return g.doGraphQL(ctx, graphqlURL, tok.Token, mutation, map[string]any{"threadId": threadID}, nil)
}

// SubmitReview finalizes an existing PENDING review (GraphQL) or submits a new
// review with optional batched inline comments (REST).
func (g *GitHubProvider) SubmitReview(ctx context.Context, repo RepoRef, p SubmitReviewParams) error {
	if err := validateRepoRef(repo); err != nil {
		return err
	}
	event, err := normalizeReviewEvent(p.Event)
	if err != nil {
		return err
	}
	tok, restBase, graphqlURL, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return err
	}

	if pendingID := strings.TrimSpace(p.PendingReviewID); pendingID != "" {
		const mutation = `mutation SubmitPendingReview($input: SubmitPullRequestReviewInput!) {
  submitPullRequestReview(input: $input) {
    pullRequestReview { id state }
  }
}`
		input := map[string]any{
			"pullRequestReviewId": pendingID,
			"event":               event,
		}
		if p.Body != "" {
			input["body"] = p.Body
		}
		return g.doGraphQL(ctx, graphqlURL, tok.Token, mutation, map[string]any{"input": input}, nil)
	}

	if p.PRNumber <= 0 {
		return errors.New("PR 编号必须大于 0")
	}
	payload := map[string]any{
		"event": event,
	}
	if p.Body != "" {
		payload["body"] = p.Body
	}
	if strings.TrimSpace(p.CommitSHA) != "" {
		payload["commit_id"] = strings.TrimSpace(p.CommitSHA)
	}
	if len(p.Comments) > 0 {
		comments := make([]map[string]any, 0, len(p.Comments))
		for _, c := range p.Comments {
			side := normalizeDiffSide(c.Side)
			item := map[string]any{
				"path": c.Path,
				"line": c.Line,
				"side": side,
				"body": c.Body,
			}
			if c.StartLine > 0 && c.StartLine != c.Line {
				startSide := side
				if strings.TrimSpace(c.StartSide) != "" {
					startSide = normalizeDiffSide(c.StartSide)
				}
				item["start_line"] = c.StartLine
				item["start_side"] = startSide
			}
			comments = append(comments, item)
		}
		payload["comments"] = comments
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/reviews",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), p.PRNumber)
	return g.doRESTJSON(ctx, http.MethodPost, endpoint, tok.Token, payload, nil)
}

// MergePR merges a Pull Request via REST PUT /repos/{owner}/{repo}/pulls/{number}/merge.
func (g *GitHubProvider) MergePR(ctx context.Context, repo RepoRef, p MergeParams) error {
	if err := validateRepoRef(repo); err != nil {
		return err
	}
	if p.PRNumber <= 0 {
		return errors.New("PR 编号必须大于 0")
	}
	method := p.Method
	if method == "" {
		method = MergeSquash
	}
	switch method {
	case MergeSquash, MergeCommit, MergeRebase:
	default:
		return fmt.Errorf("不支持的合并方式: %q", method)
	}

	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return err
	}

	payload := map[string]any{
		"merge_method": string(method),
	}
	if strings.TrimSpace(p.CommitTitle) != "" {
		payload["commit_title"] = p.CommitTitle
	}
	if strings.TrimSpace(p.CommitMessage) != "" {
		payload["commit_message"] = p.CommitMessage
	}
	if strings.TrimSpace(p.SHA) != "" {
		payload["sha"] = strings.TrimSpace(p.SHA)
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/merge",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), p.PRNumber)
	return g.doRESTJSON(ctx, http.MethodPut, endpoint, tok.Token, payload, nil)
}

// RequestReviewers requests reviews from the given GitHub logins via REST.
func (g *GitHubProvider) RequestReviewers(ctx context.Context, repo RepoRef, prNumber int, logins []string) error {
	if err := validateRepoRef(repo); err != nil {
		return err
	}
	if prNumber <= 0 {
		return errors.New("PR 编号必须大于 0")
	}
	cleaned := make([]string, 0, len(logins))
	for _, l := range logins {
		if trimmed := strings.TrimPrefix(strings.TrimSpace(l), "@"); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return errors.New("请至少指定一位 Reviewer")
	}

	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return err
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/requested_reviewers",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), prNumber)
	return g.doRESTJSON(ctx, http.MethodPost, endpoint, tok.Token, map[string]any{
		"reviewers": cleaned,
	}, nil)
}

// ListRepoLabels fetches the repository's configured GitHub labels (up to 300).
func (g *GitHubProvider) ListRepoLabels(ctx context.Context, repo RepoRef) ([]Label, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	nextURL := fmt.Sprintf("%s/repos/%s/%s/labels?per_page=100",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo))

	var all []Label
	for page := 0; page < 3 && nextURL != ""; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, nextURL, nil)
		if err != nil {
			return nil, err
		}
		setGitHubHeaders(req, tok.Token, false)

		resp, err := g.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("获取仓库标签失败: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, formatGitHubHTTPError(resp.StatusCode, resp.Header, body)
		}

		var items []struct {
			Name        string `json:"name"`
			Color       string `json:"color"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, fmt.Errorf("解析仓库标签失败: %w", err)
		}
		for _, it := range items {
			if name := strings.TrimSpace(it.Name); name != "" {
				all = append(all, Label{
					Name:        name,
					Color:       strings.TrimPrefix(strings.TrimSpace(it.Color), "#"),
					Description: strings.TrimSpace(it.Description),
				})
			}
		}
		nextURL = parseNextLink(resp.Header.Get("Link"))
	}
	return all, nil
}

// SetPRLabels replaces all labels on a GitHub Pull Request atomically via the
// Issues Labels REST endpoint and returns the resulting label list with colors.
func (g *GitHubProvider) SetPRLabels(ctx context.Context, repo RepoRef, prNumber int, labels []string) ([]Label, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	if prNumber <= 0 {
		return nil, errors.New("PR 编号必须大于 0")
	}

	cleaned := make([]string, 0, len(labels))
	seen := make(map[string]bool, len(labels))
	for _, lb := range labels {
		name := strings.TrimSpace(lb)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, name)
	}

	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/labels",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), prNumber)
	var respItems []struct {
		Name        string `json:"name"`
		Color       string `json:"color"`
		Description string `json:"description"`
	}
	if err := g.doRESTJSON(ctx, http.MethodPut, endpoint, tok.Token, map[string]any{
		"labels": cleaned,
	}, &respItems); err != nil {
		return nil, err
	}
	out := make([]Label, 0, len(respItems))
	for _, it := range respItems {
		if name := strings.TrimSpace(it.Name); name != "" {
			out = append(out, Label{
				Name:        name,
				Color:       strings.TrimPrefix(strings.TrimSpace(it.Color), "#"),
				Description: strings.TrimSpace(it.Description),
			})
		}
	}
	return out, nil
}

// UpdatePR updates mutable metadata (title and/or body) on a GitHub Pull Request.
func (g *GitHubProvider) UpdatePR(ctx context.Context, repo RepoRef, prNumber int, p UpdatePRParams) (*PullRequest, error) {
	if err := validateRepoRef(repo); err != nil {
		return nil, err
	}
	if prNumber <= 0 {
		return nil, errors.New("PR 编号必须大于 0")
	}
	payload := map[string]any{}
	if p.Title != nil {
		title := strings.TrimSpace(*p.Title)
		if title == "" {
			return nil, errors.New("PR 标题不能为空")
		}
		payload["title"] = title
	}
	if p.Body != nil {
		payload["body"] = *p.Body
	}
	if len(payload) == 0 {
		return nil, errors.New("未提供需要更新的字段")
	}

	tok, restBase, _, err := g.resolveEndpointAndToken(ctx, repo)
	if err != nil {
		return nil, err
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d",
		restBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), prNumber)
	var resp struct {
		NodeID    string `json:"node_id"`
		Number    int    `json:"number"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		State     string `json:"state"`
		Draft     bool   `json:"draft"`
		HTMLURL   string `json:"html_url"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := g.doRESTJSON(ctx, http.MethodPatch, endpoint, tok.Token, payload, &resp); err != nil {
		return nil, err
	}
	return &PullRequest{
		ID:        resp.NodeID,
		Number:    nonZero(resp.Number, prNumber),
		Title:     resp.Title,
		Body:      resp.Body,
		IsDraft:   resp.Draft,
		URL:       resp.HTMLURL,
		UpdatedAt: parseGitHubTime(resp.UpdatedAt),
	}, nil
}

// --- HTTP / GraphQL Transport Helpers ---

func (g *GitHubProvider) resolveEndpointAndToken(ctx context.Context, repo RepoRef) (TokenResult, string, string, error) {
	host := normalizeHost(repo.Host)
	if host == "" {
		host = "github.com"
	}
	tok, resolveErr := g.auth.Resolve(ctx, host, repo.HostAlias, repo.Owner)
	restBase, graphqlURL := g.endpoints(host, tok.APIBaseURL)
	if tok.Token == "" {
		if resolveErr != nil {
			return tok, restBase, graphqlURL, fmt.Errorf("%w: %v", ErrUnauthenticated, resolveErr)
		}
		return tok, restBase, graphqlURL, fmt.Errorf("%w: 未配置 GitHub 认证凭据，请在设置中配置 Token、登录 gh CLI 或设置 GH_TOKEN 环境变量", ErrUnauthenticated)
	}
	return tok, restBase, graphqlURL, nil
}

func (g *GitHubProvider) endpoints(host, customAPIBase string) (string, string) {
	if g.baseURLOverride != "" {
		return GitHubEndpoints(host, g.baseURLOverride)
	}
	return GitHubEndpoints(host, customAPIBase)
}

func (g *GitHubProvider) cacheViewer(restBase, token string, u User) {
	key := viewerCacheKey(restBase, token)
	g.mu.Lock()
	if g.viewerCache == nil {
		g.viewerCache = make(map[string]cachedViewer)
	}
	g.viewerCache[key] = cachedViewer{
		user:      u,
		expiresAt: time.Now().Add(defaultViewerCacheTTL),
	}
	g.mu.Unlock()
}

func (g *GitHubProvider) doGraphQL(ctx context.Context, graphqlURL, token, query string, variables map[string]any, out any) error {
	reqBody := map[string]any{
		"query": query,
	}
	if len(variables) > 0 {
		reqBody["variables"] = variables
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, graphqlURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	setGitHubHeaders(req, token, true)

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub GraphQL 请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return formatGitHubHTTPError(resp.StatusCode, resp.Header, body)
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("解析 GitHub GraphQL 响应失败: %w", err)
	}
	if len(envelope.Errors) > 0 {
		msgs := make([]string, 0, len(envelope.Errors))
		for _, ge := range envelope.Errors {
			if m := strings.TrimSpace(ge.Message); m != "" {
				msgs = append(msgs, m)
			}
		}
		if len(msgs) > 0 && (len(envelope.Data) == 0 || string(bytes.TrimSpace(envelope.Data)) == "null") {
			return fmt.Errorf("GitHub GraphQL 错误: %s", strings.Join(msgs, "; "))
		}
		// Even with partial data, surface errors for mutations (out == nil) or NOT_FOUND/FORBIDDEN.
		if out == nil && len(msgs) > 0 {
			return fmt.Errorf("GitHub GraphQL 错误: %s", strings.Join(msgs, "; "))
		}
		for _, ge := range envelope.Errors {
			if strings.EqualFold(ge.Type, "NOT_FOUND") || strings.EqualFold(ge.Type, "FORBIDDEN") {
				return fmt.Errorf("GitHub GraphQL 错误 (%s): %s", ge.Type, strings.Join(msgs, "; "))
			}
		}
	}
	if out != nil && len(envelope.Data) > 0 && string(bytes.TrimSpace(envelope.Data)) != "null" {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("解析 GitHub GraphQL 数据失败: %w", err)
		}
	}
	return nil
}

func (g *GitHubProvider) doRESTJSON(ctx context.Context, method, endpoint, token string, payload any, out any) error {
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return err
	}
	setGitHubHeaders(req, token, payload != nil)

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub REST 请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return formatGitHubHTTPError(resp.StatusCode, resp.Header, body)
	}
	if out != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("解析 GitHub REST 响应失败: %w", err)
		}
	}
	return nil
}

func setGitHubHeaders(req *http.Request, token string, hasJSONBody bool) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Gode-PR-Client")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if hasJSONBody {
		req.Header.Set("Content-Type", "application/json")
	}
}

func formatGitHubHTTPError(status int, header http.Header, body []byte) error {
	var ghErr struct {
		Message string `json:"message"`
		Errors  []struct {
			Resource string `json:"resource"`
			Field    string `json:"field"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(body, &ghErr)

	var details []string
	if msg := strings.TrimSpace(ghErr.Message); msg != "" {
		details = append(details, msg)
	}
	for _, item := range ghErr.Errors {
		switch {
		case strings.TrimSpace(item.Message) != "":
			details = append(details, strings.TrimSpace(item.Message))
		case item.Field != "" && item.Code != "":
			details = append(details, fmt.Sprintf("%s: %s", item.Field, item.Code))
		}
	}
	detail := strings.Join(details, "; ")
	if detail == "" {
		detail = strings.TrimSpace(string(body))
		if len(detail) > 200 {
			detail = detail[:200] + "..."
		}
	}

	switch status {
	case http.StatusUnauthorized:
		if detail != "" {
			return fmt.Errorf("GitHub 认证失败 (401)：Token 无效或已过期，请检查设置或重新运行 gh auth login（%s）", detail)
		}
		return errors.New("GitHub 认证失败 (401)：Token 无效或已过期，请检查设置或重新运行 gh auth login")
	case http.StatusForbidden:
		if header.Get("X-RateLimit-Remaining") == "0" || strings.Contains(strings.ToLower(detail), "rate limit") {
			return fmt.Errorf("GitHub API 速率限制已触发 (403)：请稍后重试（%s）", detail)
		}
		if header.Get("X-GitHub-SSO") != "" || strings.Contains(strings.ToLower(detail), "saml") {
			return fmt.Errorf("GitHub 组织需要 SAML SSO 授权 (403)：请为当前 Token 启用 SSO 授权（%s）", detail)
		}
		if detail != "" {
			return fmt.Errorf("GitHub 权限不足 (403)：请确认 Token 具备 repo/pull_requests 权限（%s）", detail)
		}
		return errors.New("GitHub 权限不足 (403)：请确认 Token 具备 repo/pull_requests 权限")
	case http.StatusNotFound:
		if detail != "" {
			return fmt.Errorf("未找到 GitHub 资源 (404)：请确认仓库/PR 存在且 Token 有访问权限（%s）", detail)
		}
		return errors.New("未找到 GitHub 资源 (404)：请确认仓库/PR 存在且 Token 有访问权限")
	case http.StatusUnprocessableEntity:
		if detail != "" {
			return fmt.Errorf("GitHub 参数校验失败 (422)：%s", detail)
		}
		return errors.New("GitHub 参数校验失败 (422)")
	default:
		if detail != "" {
			return fmt.Errorf("GitHub API 错误 (HTTP %d)：%s", status, detail)
		}
		return fmt.Errorf("GitHub API 错误 (HTTP %d)", status)
	}
}

// --- GraphQL / REST Response DTOs & Converters ---

type gqlActor struct {
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatarUrl"`
}

func (a gqlActor) toUser() User {
	return User{
		Login:     a.Login,
		Name:      a.Name,
		AvatarURL: a.AvatarURL,
	}
}

type gqlPRSummary struct {
	ID                  string `json:"id"`
	Number              int    `json:"number"`
	Title               string `json:"title"`
	Body                string `json:"body"`
	State               string `json:"state"`
	IsDraft             bool   `json:"isDraft"`
	URL                 string `json:"url"`
	CreatedAt           string `json:"createdAt"`
	UpdatedAt           string `json:"updatedAt"`
	MergedAt            string `json:"mergedAt"`
	HeadRefName         string `json:"headRefName"`
	HeadRefOid          string `json:"headRefOid"`
	HeadRepositoryOwner *struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
	BaseRefName    string   `json:"baseRefName"`
	BaseRefOid     string   `json:"baseRefOid"`
	Additions      int      `json:"additions"`
	Deletions      int      `json:"deletions"`
	ChangedFiles   int      `json:"changedFiles"`
	Mergeable      string   `json:"mergeable"`
	ReviewDecision string   `json:"reviewDecision"`
	Author         gqlActor `json:"author"`
	Labels         struct {
		Nodes []struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"nodes"`
	} `json:"labels"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer struct {
				Typename  string `json:"__typename"`
				Login     string `json:"login"`
				Name      string `json:"name"`
				Slug      string `json:"slug"`
				AvatarURL string `json:"avatarUrl"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	LatestReviews struct {
		Nodes []struct {
			State  string   `json:"state"`
			Author gqlActor `json:"author"`
		} `json:"nodes"`
	} `json:"latestReviews"`
	Comments struct {
		TotalCount int `json:"totalCount"`
	} `json:"comments"`
	ReviewThreads struct {
		TotalCount int `json:"totalCount"`
	} `json:"reviewThreads"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					Contexts struct {
						Nodes []gqlCheckContextNode `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

type gqlCheckContextNode struct {
	Typename    string `json:"__typename"`
	ID          string `json:"id"`
	DatabaseID  int64  `json:"databaseId"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	StartedAt   string `json:"startedAt"`
	CompletedAt string `json:"completedAt"`
	DetailsURL  string `json:"detailsUrl"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	Text        string `json:"text"`

	// StatusContext fields
	Context     string `json:"context"`
	State       string `json:"state"`
	Description string `json:"description"`
	TargetURL   string `json:"targetUrl"`
	CreatedAt   string `json:"createdAt"`
}

func (c gqlCheckContextNode) toCheckRun() CheckRun {
	if strings.EqualFold(c.Typename, "StatusContext") || (c.Name == "" && c.Context != "") {
		status := "COMPLETED"
		if strings.EqualFold(c.State, "PENDING") || strings.EqualFold(c.State, "EXPECTED") {
			status = "IN_PROGRESS"
		}
		return CheckRun{
			ID:         c.ID,
			Name:       c.Context,
			Status:     status,
			Conclusion: strings.ToUpper(c.State),
			DetailsURL: c.TargetURL,
			Summary:    c.Description,
		}
	}

	jobID := c.DatabaseID
	if jobID <= 0 {
		jobID = extractActionsJobID(c.DetailsURL)
	}
	summary := strings.TrimSpace(c.Summary)
	title := strings.TrimSpace(c.Title)
	if title != "" && summary != "" && !strings.HasPrefix(summary, title) {
		summary = title + "\n" + summary
	} else if summary == "" {
		summary = title
	}
	if summary == "" && strings.TrimSpace(c.Text) != "" {
		summary = strings.TrimSpace(c.Text)
		if len(summary) > 4096 {
			summary = summary[:4096] + "..."
		}
	}

	return CheckRun{
		ID:         c.ID,
		Name:       c.Name,
		Status:     strings.ToUpper(c.Status),
		Conclusion: strings.ToUpper(c.Conclusion),
		Duration:   formatCheckDuration(c.StartedAt, c.CompletedAt),
		DetailsURL: c.DetailsURL,
		Summary:    summary,
		JobID:      jobID,
	}
}

type gqlCommentNode struct {
	ID                string   `json:"id"`
	DatabaseID        int64    `json:"databaseId"`
	Body              string   `json:"body"`
	CreatedAt         string   `json:"createdAt"`
	UpdatedAt         string   `json:"updatedAt"`
	URL               string   `json:"url"`
	State             string   `json:"state"`
	Author            gqlActor `json:"author"`
	PullRequestReview *struct {
		ID    string `json:"id"`
		State string `json:"state"`
	} `json:"pullRequestReview"`
}

func (c gqlCommentNode) toComment() Comment {
	isPending := strings.EqualFold(c.State, "PENDING") ||
		(c.PullRequestReview != nil && strings.EqualFold(c.PullRequestReview.State, "PENDING"))
	return Comment{
		ID:         c.ID,
		DatabaseID: c.DatabaseID,
		Author:     c.Author.toUser(),
		Body:       c.Body,
		CreatedAt:  parseGitHubTime(c.CreatedAt),
		UpdatedAt:  parseGitHubTime(c.UpdatedAt),
		IsPending:  isPending,
		URL:        c.URL,
	}
}

type gqlThreadNode struct {
	ID           string `json:"id"`
	Path         string `json:"path"`
	Line         int    `json:"line"`
	StartLine    int    `json:"startLine"`
	OriginalLine int    `json:"originalLine"`
	DiffSide     string `json:"diffSide"`
	IsResolved   bool   `json:"isResolved"`
	IsOutdated   bool   `json:"isOutdated"`
	Comments     struct {
		Nodes []gqlCommentNode `json:"nodes"`
	} `json:"comments"`
}

type gqlPRDetailNode struct {
	gqlPRSummary
	CommitsList struct {
		Nodes []struct {
			Commit struct {
				Oid            string `json:"oid"`
				AbbreviatedOid string `json:"abbreviatedOid"`
				Message        string `json:"message"`
				AuthoredDate   string `json:"authoredDate"`
				Additions      int    `json:"additions"`
				Deletions      int    `json:"deletions"`
				Author         struct {
					Name string `json:"name"`
					User *struct {
						Login string `json:"login"`
					} `json:"user"`
				} `json:"author"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
	HeadCommit struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					Contexts struct {
						Nodes []gqlCheckContextNode `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"headCommit"`
	ReviewThreadsDetail struct {
		TotalCount int             `json:"totalCount"`
		Nodes      []gqlThreadNode `json:"nodes"`
	} `json:"reviewThreads"`
	CommentsDetail struct {
		TotalCount int              `json:"totalCount"`
		Nodes      []gqlCommentNode `json:"nodes"`
	} `json:"comments"`
	Reviews struct {
		Nodes []struct {
			ID          string   `json:"id"`
			DatabaseID  int64    `json:"databaseId"`
			State       string   `json:"state"`
			Body        string   `json:"body"`
			CreatedAt   string   `json:"createdAt"`
			UpdatedAt   string   `json:"updatedAt"`
			SubmittedAt string   `json:"submittedAt"`
			URL         string   `json:"url"`
			Author      gqlActor `json:"author"`
		} `json:"nodes"`
	} `json:"reviews"`
}

func (n gqlPRSummary) toPullRequest(viewerLogin string) PullRequest {
	state := mapPRState(n.State, n.IsDraft)
	var mergedAt *time.Time
	if t := parseGitHubTime(n.MergedAt); !t.IsZero() {
		mergedAt = &t
	}
	headOwner := ""
	if n.HeadRepositoryOwner != nil {
		headOwner = n.HeadRepositoryOwner.Login
	}

	labels := make([]Label, 0, len(n.Labels.Nodes))
	for _, l := range n.Labels.Nodes {
		labels = append(labels, Label{Name: l.Name, Color: l.Color})
	}

	// Merge latestReviews + pending reviewRequests cleanly.
	reviewerIdx := make(map[string]int)
	reviewers := make([]Reviewer, 0, len(n.LatestReviews.Nodes)+len(n.ReviewRequests.Nodes))
	for _, rv := range n.LatestReviews.Nodes {
		if rv.Author.Login == "" {
			continue
		}
		key := strings.ToLower(rv.Author.Login)
		r := Reviewer{
			User:  rv.Author.toUser(),
			State: ReviewDecision(strings.ToUpper(rv.State)),
		}
		if idx, exists := reviewerIdx[key]; exists {
			reviewers[idx] = r
		} else {
			reviewerIdx[key] = len(reviewers)
			reviewers = append(reviewers, r)
		}
	}

	reviewRequested := false
	for _, req := range n.ReviewRequests.Nodes {
		rr := req.RequestedReviewer
		login := rr.Login
		name := rr.Name
		if login == "" && rr.Slug != "" {
			login = rr.Slug
		}
		if login == "" {
			continue
		}
		if viewerLogin != "" && strings.EqualFold(login, viewerLogin) {
			reviewRequested = true
		}
		key := strings.ToLower(login)
		pending := Reviewer{
			User:  User{Login: login, Name: name, AvatarURL: rr.AvatarURL},
			State: ReviewPending,
		}
		if idx, exists := reviewerIdx[key]; exists {
			reviewers[idx].State = ReviewPending
		} else {
			reviewerIdx[key] = len(reviewers)
			reviewers = append(reviewers, pending)
		}
	}

	var checksSummary ChecksSummary
	if len(n.Commits.Nodes) > 0 && n.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
		for _, ctxNode := range n.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts.Nodes {
			accumulateCheckSummary(&checksSummary, ctxNode.Typename, ctxNode.Status, ctxNode.Conclusion, ctxNode.State)
		}
	}

	return PullRequest{
		ID:              n.ID,
		Number:          n.Number,
		Title:           n.Title,
		Body:            n.Body,
		State:           state,
		IsDraft:         n.IsDraft,
		Author:          n.Author.toUser(),
		HeadRef:         n.HeadRefName,
		HeadSHA:         n.HeadRefOid,
		HeadRepoOwner:   headOwner,
		BaseRef:         n.BaseRefName,
		BaseSHA:         n.BaseRefOid,
		URL:             n.URL,
		CreatedAt:       parseGitHubTime(n.CreatedAt),
		UpdatedAt:       parseGitHubTime(n.UpdatedAt),
		MergedAt:        mergedAt,
		Additions:       n.Additions,
		Deletions:       n.Deletions,
		ChangedFiles:    n.ChangedFiles,
		Mergeable:       n.Mergeable,
		ReviewDecision:  ReviewDecision(strings.ToUpper(n.ReviewDecision)),
		ReviewRequested: reviewRequested,
		IsMine:          viewerLogin != "" && strings.EqualFold(n.Author.Login, viewerLogin),
		Labels:          labels,
		Reviewers:       reviewers,
		ChecksSummary:   checksSummary,
		CommentCount:    n.Comments.TotalCount + n.ReviewThreads.TotalCount,
	}
}

type restUser struct {
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

func (u restUser) toUser() User {
	return User{Login: u.Login, Name: u.Name, AvatarURL: u.AvatarURL}
}

type restPRResponse struct {
	NodeID       string   `json:"node_id"`
	Number       int      `json:"number"`
	Title        string   `json:"title"`
	Body         string   `json:"body"`
	State        string   `json:"state"`
	Draft        bool     `json:"draft"`
	HTMLURL      string   `json:"html_url"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
	MergedAt     string   `json:"merged_at"`
	Additions    int      `json:"additions"`
	Deletions    int      `json:"deletions"`
	ChangedFiles int      `json:"changed_files"`
	User         restUser `json:"user"`
	Head         struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			Owner struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"base"`
}

func (r restPRResponse) toPullRequest() PullRequest {
	state := mapPRState(r.State, r.Draft)
	var mergedAt *time.Time
	if t := parseGitHubTime(r.MergedAt); !t.IsZero() {
		mergedAt = &t
		state = StateMerged
	}
	headOwner := ""
	if r.Head.Repo != nil {
		headOwner = r.Head.Repo.Owner.Login
	}
	return PullRequest{
		ID:            r.NodeID,
		Number:        r.Number,
		Title:         r.Title,
		Body:          r.Body,
		State:         state,
		IsDraft:       r.Draft,
		Author:        r.User.toUser(),
		HeadRef:       r.Head.Ref,
		HeadSHA:       r.Head.SHA,
		HeadRepoOwner: headOwner,
		BaseRef:       r.Base.Ref,
		BaseSHA:       r.Base.SHA,
		URL:           r.HTMLURL,
		CreatedAt:     parseGitHubTime(r.CreatedAt),
		UpdatedAt:     parseGitHubTime(r.UpdatedAt),
		MergedAt:      mergedAt,
		Additions:     r.Additions,
		Deletions:     r.Deletions,
		ChangedFiles:  r.ChangedFiles,
	}
}

type restCommentResponse struct {
	ID        int64    `json:"id"`
	NodeID    string   `json:"node_id"`
	Body      string   `json:"body"`
	HTMLURL   string   `json:"html_url"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
	User      restUser `json:"user"`
}

func (r restCommentResponse) toComment() Comment {
	return Comment{
		ID:         r.NodeID,
		DatabaseID: r.ID,
		Author:     r.User.toUser(),
		Body:       r.Body,
		CreatedAt:  parseGitHubTime(r.CreatedAt),
		UpdatedAt:  parseGitHubTime(r.UpdatedAt),
		URL:        r.HTMLURL,
	}
}

type restReviewCommentResponse struct {
	restCommentResponse
	Path         string `json:"path"`
	Line         int    `json:"line"`
	StartLine    int    `json:"start_line"`
	OriginalLine int    `json:"original_line"`
	Side         string `json:"side"`
}

// --- Pure Utility Helpers ---

func validateRepoRef(repo RepoRef) error {
	if strings.TrimSpace(repo.Owner) == "" || strings.TrimSpace(repo.Repo) == "" {
		return errors.New("仓库信息不完整（缺少 owner 或 repo）")
	}
	return nil
}

func graphqlStatesForFilter(filter FilterState) []string {
	switch filter {
	case "", FilterOpen:
		return []string{"OPEN"}
	case FilterClosed:
		return []string{"CLOSED"}
	case FilterMerged:
		return []string{"MERGED"}
	case FilterAll:
		return []string{"OPEN", "CLOSED", "MERGED"}
	default:
		return []string{"OPEN"}
	}
}

func mapPRState(rawState string, isDraft bool) State {
	switch strings.ToUpper(strings.TrimSpace(rawState)) {
	case "MERGED":
		return StateMerged
	case "CLOSED":
		return StateClosed
	case "OPEN":
		if isDraft {
			return StateDraft
		}
		return StateOpen
	default:
		if isDraft {
			return StateDraft
		}
		return StateOpen
	}
}

func accumulateCheckSummary(sum *ChecksSummary, typename, status, conclusion, ctxState string) {
	if strings.EqualFold(typename, "StatusContext") || (status == "" && ctxState != "") {
		switch strings.ToUpper(ctxState) {
		case "SUCCESS":
			sum.Pass++
		case "FAILURE", "ERROR":
			sum.Fail++
		default:
			sum.Pending++
		}
		sum.Total = sum.Pass + sum.Fail + sum.Pending
		return
	}

	if !strings.EqualFold(status, "COMPLETED") {
		sum.Pending++
	} else {
		switch strings.ToUpper(conclusion) {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			sum.Pass++
		case "FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE":
			sum.Fail++
		default:
			sum.Pending++
		}
	}
	sum.Total = sum.Pass + sum.Fail + sum.Pending
}

func matchesListOptions(item PullRequest, opts ListOptions) bool {
	if opts.OnlyMine && !item.IsMine {
		return false
	}
	if opts.ReviewRequested && !item.ReviewRequested {
		return false
	}
	if author := strings.TrimSpace(opts.Author); author != "" && !strings.EqualFold(item.Author.Login, author) {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(opts.Query))
	if q == "" {
		return true
	}
	numStr := "#" + strconv.Itoa(item.Number)
	if strings.Contains(numStr, q) ||
		strings.Contains(strconv.Itoa(item.Number), q) ||
		strings.Contains(strings.ToLower(item.Title), q) ||
		strings.Contains(strings.ToLower(item.Author.Login), q) ||
		strings.Contains(strings.ToLower(item.HeadRef), q) ||
		strings.Contains(strings.ToLower(item.BaseRef), q) {
		return true
	}
	for _, lbl := range item.Labels {
		if strings.Contains(strings.ToLower(lbl.Name), q) {
			return true
		}
	}
	return false
}

func normalizeDiffSide(side string) string {
	switch strings.ToUpper(strings.TrimSpace(side)) {
	case "LEFT":
		return "LEFT"
	default:
		return "RIGHT"
	}
}

func normalizeReviewEvent(ev string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(ev)) {
	case "", "COMMENT", "COMMENTED":
		return ReviewEventComment, nil
	case "APPROVE", "APPROVED":
		return ReviewEventApprove, nil
	case "REQUEST_CHANGES", "CHANGES_REQUESTED":
		return ReviewEventRequestChanges, nil
	default:
		return "", fmt.Errorf("不支持的 Review 事件类型: %q", ev)
	}
}

func extractActionsJobID(detailsURL string) int64 {
	m := actionsJobIDPattern.FindStringSubmatch(detailsURL)
	if len(m) == 0 {
		return 0
	}
	raw := m[1]
	if raw == "" {
		raw = m[2]
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func formatCheckDuration(startedAt, completedAt string) string {
	s := parseGitHubTime(startedAt)
	e := parseGitHubTime(completedAt)
	if s.IsZero() || e.IsZero() || e.Before(s) {
		return ""
	}
	d := e.Sub(s).Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	if mins < 60 {
		if secs == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, secs)
	}
	hours := mins / 60
	mins = mins % 60
	return fmt.Sprintf("%dh %dm", hours, mins)
}

func formatCheckFallback(check CheckRun) string {
	var parts []string
	if s := strings.TrimSpace(check.Summary); s != "" {
		parts = append(parts, s)
	}
	if u := strings.TrimSpace(check.DetailsURL); u != "" {
		parts = append(parts, "Details: "+u)
	}
	return strings.Join(parts, "\n\n")
}

func readLogTail(r io.Reader, maxTail, maxTotal int64) (string, bool, error) {
	limited := io.LimitReader(r, maxTotal+1)
	buf := make([]byte, 0, 32*1024)
	chunk := make([]byte, 32*1024)
	var totalRead int64

	for {
		n, err := limited.Read(chunk)
		if n > 0 {
			totalRead += int64(n)
			buf = append(buf, chunk[:n]...)
			if int64(len(buf)) > maxTail*2 {
				copy(buf, buf[int64(len(buf))-maxTail:])
				buf = buf[:maxTail]
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false, err
		}
	}

	truncated := totalRead > maxTail
	if int64(len(buf)) > maxTail {
		buf = buf[int64(len(buf))-maxTail:]
	}
	// If truncation sliced in the middle of a multi-byte UTF-8 character, skip leading continuation bytes.
	if truncated {
		for len(buf) > 0 && !utf8.RuneStart(buf[0]) {
			buf = buf[1:]
		}
	}
	return string(buf), truncated, nil
}

func parseNextLink(linkHeader string) string {
	if linkHeader == "" {
		return ""
	}
	m := linkNextPattern.FindStringSubmatch(linkHeader)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func parseGitHubTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	return time.Time{}
}

func viewerCacheKey(restBase, token string) string {
	sum := sha256.Sum256([]byte(token))
	return restBase + "\x00" + hex.EncodeToString(sum[:])
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func nonZero(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}
