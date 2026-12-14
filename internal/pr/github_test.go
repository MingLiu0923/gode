package pr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// handlerTransport executes http.Handler in-process via httptest.ResponseRecorder
// so tests exercise the full net/http.Client stack (headers, redirects, bodies)
// deterministically without binding TCP ports.
type handlerTransport struct {
	handler http.Handler
}

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.handler.ServeHTTP(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

const testBaseURL = "https://api.github.test"

func newTestGitHubProvider(t *testing.T, handler http.HandlerFunc) *GitHubProvider {
	t.Helper()

	auth := NewAuthResolver([]HostAuthConfig{
		{Provider: "github", Host: "github.com", TokenRef: "test-secret-token"},
	})
	auth.ResolveSecret = func(ref string) (string, error) { return ref, nil }
	auth.RunGH = func(ctx context.Context, args ...string) (string, error) { return "", errors.New("disabled") }
	auth.LookupEnv = func(string) string { return "" }

	cli := &http.Client{Transport: handlerTransport{handler: handler}}
	return NewGitHubProviderWithClient(auth, cli, testBaseURL)
}

var testRepo = RepoRef{
	Provider: "github",
	Host:     "github.com",
	Owner:    "banmashushu",
	Repo:     "gode",
	Remote:   "origin",
}

func TestGitHubViewerAndAuthStatus(t *testing.T) {
	var gqlCalls atomic.Int32
	p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-secret-token" {
			t.Errorf("Authorization = %q", got)
		}
		gqlCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"viewer":{"login":"alice","name":"Alice Dev","avatarUrl":"https://avatars/alice"}}}`))
	})

	ctx := context.Background()
	u1, err := p.Viewer(ctx)
	if err != nil || u1.Login != "alice" || u1.Name != "Alice Dev" {
		t.Fatalf("Viewer failed: u=%+v err=%v", u1, err)
	}
	// Cached on second call.
	u2, err := p.Viewer(ctx)
	if err != nil || u2.Login != "alice" || gqlCalls.Load() != 1 {
		t.Fatalf("expected cached viewer, u=%+v calls=%d", u2, gqlCalls.Load())
	}

	status := p.AuthStatus(ctx)
	if !status.Authenticated || status.Source != "settings" || status.User.Login != "alice" {
		t.Fatalf("unexpected AuthStatus: %+v", status)
	}

	// Unauthenticated resolver reports Authenticated=false cleanly.
	unauth := NewAuthResolver(nil)
	unauth.RunGH = func(ctx context.Context, args ...string) (string, error) { return "", errors.New("no gh") }
	unauth.LookupEnv = func(string) string { return "" }
	p2 := NewGitHubProviderWithClient(unauth, nil, testBaseURL)
	st2 := p2.AuthStatus(ctx)
	if st2.Authenticated || st2.Source != "none" || st2.Error == "" {
		t.Fatalf("expected unauthenticated status, got %+v", st2)
	}
	if _, err := p2.Viewer(ctx); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated, got %v", err)
	}
}

func TestGitHubListPRsAndFindBranchPR(t *testing.T) {
	p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(req.Query, "FindBranchPR") {
			if req.Variables["head"] != "feat/pr-panel" {
				t.Errorf("expected head=feat/pr-panel, got %v", req.Variables["head"])
			}
			_, _ = w.Write([]byte(`{
				"data": {
					"viewer": {"login": "alice"},
					"repository": {
						"pullRequests": {
							"nodes": [
								{
									"id": "PR_fork",
									"number": 10,
									"title": "Fork PR",
									"state": "OPEN",
									"headRefName": "feat/pr-panel",
									"headRepositoryOwner": {"login": "contributor"},
									"baseRefName": "main",
									"author": {"login": "contributor"}
								},
								{
									"id": "PR_origin",
									"number": 11,
									"title": "Origin PR",
									"state": "OPEN",
									"headRefName": "feat/pr-panel",
									"headRepositoryOwner": {"login": "banmashushu"},
									"baseRefName": "main",
									"author": {"login": "alice"}
								}
							]
						}
					}
				}
			}`))
			return
		}

		// ListPRs response
		_, _ = w.Write([]byte(`{
			"data": {
				"viewer": {"login": "alice"},
				"repository": {
					"pullRequests": {
						"nodes": [
							{
								"id": "PR_1",
								"number": 42,
								"title": "Add PR review panel",
								"body": "Implements PR integration",
								"state": "OPEN",
								"isDraft": false,
								"url": "https://github.com/banmashushu/gode/pull/42",
								"createdAt": "2026-06-01T10:00:00Z",
								"updatedAt": "2026-06-01T11:00:00Z",
								"headRefName": "feat/pr",
								"headRefOid": "abc1234",
								"headRepositoryOwner": {"login": "banmashushu"},
								"baseRefName": "main",
								"baseRefOid": "def5678",
								"additions": 320,
								"deletions": 45,
								"changedFiles": 7,
								"mergeable": "MERGEABLE",
								"reviewDecision": "APPROVED",
								"author": {"login": "alice", "name": "Alice"},
								"labels": {"nodes": [{"name": "enhancement", "color": "0e8a16"}]},
								"reviewRequests": {"nodes": [{"requestedReviewer": {"__typename": "User", "login": "bob"}}]},
								"latestReviews": {"nodes": [{"state": "APPROVED", "author": {"login": "carol"}}]},
								"comments": {"totalCount": 3},
								"reviewThreads": {"totalCount": 2},
								"commits": {
									"nodes": [{
										"commit": {
											"statusCheckRollup": {
												"contexts": {
													"nodes": [
														{"__typename": "CheckRun", "status": "COMPLETED", "conclusion": "SUCCESS"},
														{"__typename": "CheckRun", "status": "COMPLETED", "conclusion": "FAILURE"},
														{"__typename": "CheckRun", "status": "IN_PROGRESS", "conclusion": ""},
														{"__typename": "StatusContext", "state": "SUCCESS"}
													]
												}
											}
										}
									}]
								}
							},
							{
								"id": "PR_2",
								"number": 43,
								"title": "WIP: draft refactor",
								"state": "OPEN",
								"isDraft": true,
								"headRefName": "chore/draft",
								"baseRefName": "main",
								"author": {"login": "bob"},
								"reviewRequests": {"nodes": [{"requestedReviewer": {"__typename": "User", "login": "alice"}}]}
							}
						]
					}
				}
			}
		}`))
	})

	ctx := context.Background()
	list, err := p.ListPRs(ctx, testRepo, ListOptions{State: FilterOpen})
	if err != nil {
		t.Fatalf("ListPRs: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 PRs, got %d", len(list))
	}

	pr1 := list[0]
	if pr1.Number != 42 || pr1.State != StateOpen || !pr1.IsMine || pr1.ReviewRequested {
		t.Fatalf("unexpected PR #42 metadata: %+v", pr1)
	}
	if pr1.ChecksSummary != (ChecksSummary{Pass: 2, Fail: 1, Pending: 1, Total: 4}) {
		t.Fatalf("unexpected ChecksSummary: %+v", pr1.ChecksSummary)
	}
	if pr1.CommentCount != 5 || len(pr1.Reviewers) != 2 || len(pr1.Labels) != 1 {
		t.Fatalf("unexpected reviewers/comments/labels: count=%d rev=%+v lbl=%+v", pr1.CommentCount, pr1.Reviewers, pr1.Labels)
	}

	pr2 := list[1]
	if pr2.State != StateDraft || !pr2.IsDraft || pr2.IsMine || !pr2.ReviewRequested {
		t.Fatalf("unexpected draft PR #43: %+v", pr2)
	}

	// Local filter: ReviewRequested + Query
	filtered, err := p.ListPRs(ctx, testRepo, ListOptions{ReviewRequested: true, Query: "refactor"})
	if err != nil || len(filtered) != 1 || filtered[0].Number != 43 {
		t.Fatalf("expected filtered PR #43, got %+v err=%v", filtered, err)
	}

	// FindBranchPR prefers repo owner branch over fork branch.
	found, err := p.FindBranchPR(ctx, testRepo, "feat/pr-panel")
	if err != nil || found == nil || found.Number != 11 {
		t.Fatalf("FindBranchPR = %+v err=%v, want #11", found, err)
	}
}

func TestGitHubGetPRDetailParallelAndPagination(t *testing.T) {
	p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/graphql":
			_, _ = w.Write([]byte(`{
				"data": {
					"viewer": {"login": "alice"},
					"repository": {
						"pullRequest": {
							"id": "PR_node_99",
							"number": 99,
							"title": "Detail test PR",
							"body": "Body markdown",
							"state": "OPEN",
							"isDraft": false,
							"url": "https://github.com/banmashushu/gode/pull/99",
							"headRefName": "feat/detail",
							"headRefOid": "1111111111",
							"baseRefName": "main",
							"baseRefOid": "0000000000",
							"author": {"login": "alice"},
							"commits": {
								"nodes": [{
									"commit": {
										"oid": "1111111111abcdef",
										"abbreviatedOid": "1111111",
										"message": "feat: implement detail",
										"authoredDate": "2026-06-01T09:00:00Z",
										"additions": 20,
										"deletions": 2,
										"author": {"name": "Alice", "user": {"login": "alice"}}
									}
								}]
							},
							"headCommit": {
								"nodes": [{
									"commit": {
										"statusCheckRollup": {
											"contexts": {
												"nodes": [
													{
														"__typename": "CheckRun",
														"id": "CR_1",
														"databaseId": 777001,
														"name": "go test",
														"status": "COMPLETED",
														"conclusion": "SUCCESS",
														"startedAt": "2026-06-01T09:00:00Z",
														"completedAt": "2026-06-01T09:02:15Z",
														"detailsUrl": "https://github.com/banmashushu/gode/actions/runs/500/job/777001",
														"title": "Unit tests",
														"summary": "All passed"
													},
													{
														"__typename": "CheckRun",
														"id": "CR_2",
														"databaseId": 0,
														"name": "lint",
														"status": "COMPLETED",
														"conclusion": "FAILURE",
														"detailsUrl": "https://github.com/banmashushu/gode/actions/runs/500/job/888002",
														"summary": "gofmt failed"
													},
													{
														"__typename": "StatusContext",
														"id": "SC_1",
														"context": "codecov/patch",
														"state": "PENDING",
														"description": "Waiting for coverage",
														"targetUrl": "https://codecov.io/1"
													}
												]
											}
										}
									}
								}]
							},
							"reviewThreads": {
								"totalCount": 1,
								"nodes": [{
									"id": "PRRT_1",
									"path": "internal/pr/github.go",
									"line": 42,
									"startLine": 40,
									"originalLine": 42,
									"diffSide": "RIGHT",
									"isResolved": false,
									"isOutdated": false,
									"comments": {
										"nodes": [{
											"id": "PRRC_1",
											"databaseId": 5001,
											"body": "Consider caching this",
											"createdAt": "2026-06-01T10:00:00Z",
											"updatedAt": "2026-06-01T10:00:00Z",
											"state": "PENDING",
											"pullRequestReview": {"id": "PRR_pending_1", "state": "PENDING"},
											"author": {"login": "alice"}
										}]
									}
								}]
							},
							"comments": {
								"totalCount": 1,
								"nodes": [{
									"id": "IC_1",
									"databaseId": 6001,
									"body": "First timeline comment",
									"createdAt": "2026-06-01T10:30:00Z",
									"updatedAt": "2026-06-01T10:30:00Z",
									"author": {"login": "bob"}
								}]
							},
							"reviews": {
								"nodes": [
									{
										"id": "PRR_1",
										"databaseId": 7001,
										"state": "COMMENTED",
										"body": "Earlier review summary",
										"submittedAt": "2026-06-01T10:10:00Z",
										"author": {"login": "carol"}
									},
									{
										"id": "PRR_pending_1",
										"databaseId": 7002,
										"state": "PENDING",
										"body": "",
										"author": {"login": "alice"}
									}
								]
							}
						}
					}
				}
			}`))

		case r.URL.Path == "/repos/banmashushu/gode/pulls/99/files" && r.URL.Query().Get("page") == "":
			w.Header().Set("Link", `<`+testBaseURL+`/repos/banmashushu/gode/pulls/99/files?per_page=100&page=2>; rel="next"`)
			_, _ = w.Write([]byte(`[{"filename":"internal/pr/github.go","status":"added","additions":100,"deletions":0,"patch":"@@ -0,0 +1,2 @@\n+package pr"}]`))

		case r.URL.Path == "/repos/banmashushu/gode/pulls/99/files" && r.URL.Query().Get("page") == "2":
			_, _ = w.Write([]byte(`[{"filename":"internal/pr/auth.go","previous_filename":"internal/pr/old.go","status":"renamed","additions":5,"deletions":3,"patch":"@@ -1 +1 @@\n-old\n+new"}]`))

		default:
			http.NotFound(w, r)
		}
	})

	detail, err := p.GetPRDetail(context.Background(), testRepo, 99)
	if err != nil {
		t.Fatalf("GetPRDetail: %v", err)
	}
	if detail.PR.Number != 99 || detail.PendingReviewID != "PRR_pending_1" {
		t.Fatalf("unexpected PR/PendingReviewID: pr=%d pending=%q", detail.PR.Number, detail.PendingReviewID)
	}
	if len(detail.Commits) != 1 || detail.Commits[0].ShortSHA != "1111111" {
		t.Fatalf("unexpected commits: %+v", detail.Commits)
	}
	if len(detail.Files) != 2 || detail.Files[0].Patch == "" || detail.Files[1].PreviousPath != "internal/pr/old.go" {
		t.Fatalf("unexpected paginated files: %+v", detail.Files)
	}
	if len(detail.Threads) != 1 || !detail.Threads[0].IsPending || detail.Threads[0].StartLine != 40 {
		t.Fatalf("unexpected threads: %+v", detail.Threads)
	}
	if len(detail.Timeline) != 2 || detail.Timeline[0].Body != "Earlier review summary" || detail.Timeline[1].Body != "First timeline comment" {
		t.Fatalf("expected chronologically sorted timeline, got %+v", detail.Timeline)
	}
	if len(detail.Checks) != 3 {
		t.Fatalf("expected 3 checks, got %d", len(detail.Checks))
	}
	if detail.Checks[0].JobID != 777001 || detail.Checks[0].Duration != "2m 15s" {
		t.Fatalf("unexpected check[0]: %+v", detail.Checks[0])
	}
	if detail.Checks[1].JobID != 888002 {
		t.Fatalf("expected JobID parsed from detailsUrl (888002), got %+v", detail.Checks[1])
	}
	if detail.Checks[2].Name != "codecov/patch" || detail.Checks[2].Status != "IN_PROGRESS" {
		t.Fatalf("unexpected StatusContext check[2]: %+v", detail.Checks[2])
	}
	if detail.PR.ChecksSummary != (ChecksSummary{Pass: 1, Fail: 1, Pending: 1, Total: 3}) {
		t.Fatalf("unexpected ChecksSummary: %+v", detail.PR.ChecksSummary)
	}
}

func TestGitHubGetCheckLogRedirectStripsAuthAndTruncates(t *testing.T) {
	largeLog := strings.Repeat("A", 140*1024) + "END_MARKER_LINE\n"
	var storageSawAuth atomic.Bool
	var storageVisited atomic.Bool

	p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
		// Distinct target host simulating GitHub Actions blob storage redirect.
		if r.URL.Host == "pipelines.actions.test" {
			storageVisited.Store(true)
			if r.Header.Get("Authorization") != "" {
				storageSawAuth.Store(true)
				http.Error(w, "unexpected auth header on signed redirect", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, largeLog)
			return
		}

		switch r.URL.Path {
		case "/repos/banmashushu/gode/actions/jobs/777/logs":
			if r.Header.Get("Authorization") != "Bearer test-secret-token" {
				http.Error(w, "missing auth on api", http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "https://pipelines.actions.test/signed-log?sig=abc", http.StatusFound)
		case "/repos/banmashushu/gode/actions/jobs/404/logs":
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()

	// 1. Cross-host redirect strips Authorization + truncates to last 128KB.
	logText, err := p.GetCheckLog(ctx, testRepo, CheckRun{JobID: 777})
	if err != nil {
		t.Fatalf("GetCheckLog(777): %v", err)
	}
	if !storageVisited.Load() {
		t.Fatal("expected redirect to pipelines.actions.test to be followed")
	}
	if storageSawAuth.Load() {
		t.Fatal("Authorization header leaked across cross-host redirect")
	}
	if !strings.Contains(logText, "END_MARKER_LINE") || !strings.Contains(logText, "128KB") {
		t.Fatalf("expected truncated tail log containing END_MARKER_LINE, got len=%d prefix=%q", len(logText), logText[:min(80, len(logText))])
	}

	// 2. Expired/404 log falls back to Summary + DetailsURL cleanly.
	fb, err := p.GetCheckLog(ctx, testRepo, CheckRun{
		JobID:      404,
		Summary:    "3 tests failed",
		DetailsURL: "https://ci.example/run/404",
	})
	if err != nil || !strings.Contains(fb, "3 tests failed") || !strings.Contains(fb, "https://ci.example/run/404") {
		t.Fatalf("expected clean 404 fallback, got fb=%q err=%v", fb, err)
	}

	// 3. Non-Actions check (JobID == 0) returns Summary + DetailsURL without HTTP call.
	fb2, err := p.GetCheckLog(ctx, testRepo, CheckRun{
		Summary:    "External linter passed",
		DetailsURL: "https://lint.example/1",
	})
	if err != nil || !strings.Contains(fb2, "External linter passed") {
		t.Fatalf("unexpected non-actions fallback: %q err=%v", fb2, err)
	}
}

func TestGitHubWriteOperations(t *testing.T) {
	var (
		gotCreateBody        map[string]any
		gotInlineRESTBody    map[string]any
		gotPendingReviewSeen bool
		gotPendingThreadSeen bool
		gotResolveMutation   string
		gotSubmitGQLSeen     bool
		gotSubmitRESTBody    map[string]any
		gotMergeBody         map[string]any
		gotReviewersBody     map[string]any
		replyFailGQL         bool
		gotReplyRESTSeen     bool
	)

	p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/banmashushu/gode/pulls":
			_ = json.NewDecoder(r.Body).Decode(&gotCreateBody)
			_, _ = w.Write([]byte(`{"node_id":"PR_new","number":101,"title":"New PR","state":"open","draft":true,"html_url":"https://github.com/banmashushu/gode/pull/101","head":{"ref":"feat/x","sha":"aaa"},"base":{"ref":"main","sha":"bbb"},"user":{"login":"alice"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/repos/banmashushu/gode/issues/101/comments":
			_, _ = w.Write([]byte(`{"id":801,"node_id":"IC_801","body":"LGTM soon","html_url":"https://github.com/c/801","user":{"login":"alice"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/repos/banmashushu/gode/pulls/101/comments":
			_ = json.NewDecoder(r.Body).Decode(&gotInlineRESTBody)
			_, _ = w.Write([]byte(`{"id":901,"node_id":"PRRC_901","path":"main.go","line":20,"start_line":18,"side":"RIGHT","body":"nit","user":{"login":"alice"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/repos/banmashushu/gode/pulls/101/comments/901/replies":
			gotReplyRESTSeen = true
			_, _ = w.Write([]byte(`{"id":902,"node_id":"PRRC_902","body":"Fixed via REST","user":{"login":"alice"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/repos/banmashushu/gode/pulls/101/reviews":
			_ = json.NewDecoder(r.Body).Decode(&gotSubmitRESTBody)
			_, _ = w.Write([]byte(`{"id":1001}`))

		case r.Method == http.MethodPut && r.URL.Path == "/repos/banmashushu/gode/pulls/101/merge":
			_ = json.NewDecoder(r.Body).Decode(&gotMergeBody)
			_, _ = w.Write([]byte(`{"merged":true}`))

		case r.Method == http.MethodPost && r.URL.Path == "/repos/banmashushu/gode/pulls/101/requested_reviewers":
			_ = json.NewDecoder(r.Body).Decode(&gotReviewersBody)
			_, _ = w.Write([]byte(`{"requested_reviewers":[]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var req struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch {
			case strings.Contains(req.Query, "addPullRequestReviewThreadReply"):
				if replyFailGQL {
					_, _ = w.Write([]byte(`{"errors":[{"message":"thread reply unavailable"}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":{"addPullRequestReviewThreadReply":{"comment":{"id":"PRRC_gql","databaseId":903,"body":"GraphQL reply","author":{"login":"alice"}}}}}`))
			case strings.Contains(req.Query, "addPullRequestReview("):
				gotPendingReviewSeen = true
				input := req.Variables["input"].(map[string]any)
				if _, hasEvent := input["event"]; hasEvent {
					t.Errorf("pending review must omit event field, got %v", input)
				}
				_, _ = w.Write([]byte(`{"data":{"addPullRequestReview":{"pullRequestReview":{"id":"PRR_new_pending","state":"PENDING"}}}}`))
			case strings.Contains(req.Query, "addPullRequestReviewThread("):
				gotPendingThreadSeen = true
				_, _ = w.Write([]byte(`{"data":{"addPullRequestReviewThread":{"thread":{"id":"PRRT_pending","path":"a.go","line":10,"diffSide":"RIGHT","comments":{"nodes":[{"id":"PRRC_p1","databaseId":910,"body":"pending note","state":"PENDING","author":{"login":"alice"}}]}}}}}`))
			case strings.Contains(req.Query, "unresolveReviewThread("):
				gotResolveMutation = "unresolve"
				_, _ = w.Write([]byte(`{"data":{"unresolveReviewThread":{"thread":{"id":"PRRT_1","isResolved":false}}}}`))
			case strings.Contains(req.Query, "resolveReviewThread("):
				gotResolveMutation = "resolve"
				_, _ = w.Write([]byte(`{"data":{"resolveReviewThread":{"thread":{"id":"PRRT_1","isResolved":true}}}}`))
			case strings.Contains(req.Query, "submitPullRequestReview("):
				gotSubmitGQLSeen = true
				input := req.Variables["input"].(map[string]any)
				if input["event"] != "APPROVE" {
					t.Errorf("expected normalized event APPROVE, got %v", input["event"])
				}
				_, _ = w.Write([]byte(`{"data":{"submitPullRequestReview":{"pullRequestReview":{"id":"PRR_new_pending","state":"APPROVED"}}}}`))
			default:
				t.Errorf("unexpected GraphQL query: %s", req.Query)
			}
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()

	// CreatePR
	created, err := p.CreatePR(ctx, testRepo, CreatePRParams{
		Title: "New PR",
		Body:  "Details",
		Head:  "feat/x",
		Base:  "main",
		Draft: true,
	})
	if err != nil || created.Number != 101 || created.State != StateDraft || gotCreateBody["draft"] != true {
		t.Fatalf("CreatePR failed: pr=%+v err=%v body=%v", created, err, gotCreateBody)
	}

	// AddComment
	cm, err := p.AddComment(ctx, testRepo, 101, "PR_new", "LGTM soon")
	if err != nil || cm.DatabaseID != 801 {
		t.Fatalf("AddComment failed: cm=%+v err=%v", cm, err)
	}

	// AddInlineComment (immediate REST, multi-line)
	th, err := p.AddInlineComment(ctx, testRepo, AddInlineCommentParams{
		PRNumber:  101,
		CommitSHA: "aaa",
		Path:      "main.go",
		StartLine: 18,
		Line:      20,
		Side:      "RIGHT",
		Body:      "nit",
	})
	if err != nil || th.Line != 20 || gotInlineRESTBody["start_line"].(float64) != 18 {
		t.Fatalf("AddInlineComment REST failed: th=%+v err=%v body=%v", th, err, gotInlineRESTBody)
	}

	// AddInlineComment (pending GraphQL creates PENDING review + thread)
	pth, err := p.AddInlineComment(ctx, testRepo, AddInlineCommentParams{
		PRNumber:  101,
		PRNodeID:  "PR_new",
		CommitSHA: "aaa",
		Path:      "a.go",
		Line:      10,
		Body:      "pending note",
		AsPending: true,
	})
	if err != nil || !gotPendingReviewSeen || !gotPendingThreadSeen || !pth.IsPending || pth.ReviewID != "PRR_new_pending" {
		t.Fatalf("AddInlineComment pending failed: pth=%+v err=%v", pth, err)
	}

	// ReplyToThread GraphQL primary
	rep, err := p.ReplyToThread(ctx, testRepo, 101, "PRRT_1", 901, "GraphQL reply")
	if err != nil || rep.DatabaseID != 903 {
		t.Fatalf("ReplyToThread GraphQL failed: rep=%+v err=%v", rep, err)
	}

	// ReplyToThread REST fallback when GraphQL fails
	replyFailGQL = true
	rep2, err := p.ReplyToThread(ctx, testRepo, 101, "PRRT_1", 901, "Fixed via REST")
	if err != nil || !gotReplyRESTSeen || rep2.DatabaseID != 902 {
		t.Fatalf("ReplyToThread REST fallback failed: rep=%+v err=%v", rep2, err)
	}

	// ResolveThread / UnresolveThread
	if err := p.ResolveThread(ctx, testRepo, "PRRT_1", true); err != nil || gotResolveMutation != "resolve" {
		t.Fatalf("ResolveThread(true) failed: err=%v mut=%q", err, gotResolveMutation)
	}
	if err := p.ResolveThread(ctx, testRepo, "PRRT_1", false); err != nil || gotResolveMutation != "unresolve" {
		t.Fatalf("ResolveThread(false) failed: err=%v mut=%q", err, gotResolveMutation)
	}

	// SubmitReview via GraphQL PendingReviewID (with ReviewDecision normalization)
	if err := p.SubmitReview(ctx, testRepo, SubmitReviewParams{
		PRNumber:        101,
		PendingReviewID: "PRR_new_pending",
		Event:           string(ReviewApproved),
		Body:            "Ship it!",
	}); err != nil || !gotSubmitGQLSeen {
		t.Fatalf("SubmitReview GraphQL failed: err=%v seen=%v", err, gotSubmitGQLSeen)
	}

	// SubmitReview via REST with batched comments
	if err := p.SubmitReview(ctx, testRepo, SubmitReviewParams{
		PRNumber:  101,
		CommitSHA: "aaa",
		Event:     ReviewEventRequestChanges,
		Body:      "Please fix",
		Comments: []PendingDraftComment{
			{Path: "a.go", StartLine: 4, Line: 6, Side: "RIGHT", Body: "fix loop"},
		},
	}); err != nil || gotSubmitRESTBody["event"] != "REQUEST_CHANGES" {
		t.Fatalf("SubmitReview REST failed: err=%v body=%v", err, gotSubmitRESTBody)
	}
	if batch, ok := gotSubmitRESTBody["comments"].([]any); !ok || len(batch) != 1 {
		t.Fatalf("expected 1 batched comment, got %v", gotSubmitRESTBody["comments"])
	}

	// MergePR
	if err := p.MergePR(ctx, testRepo, MergeParams{
		PRNumber:    101,
		Method:      MergeSquash,
		CommitTitle: "feat: new pr (#101)",
		SHA:         "aaa",
	}); err != nil || gotMergeBody["merge_method"] != "squash" || gotMergeBody["sha"] != "aaa" {
		t.Fatalf("MergePR failed: err=%v body=%v", err, gotMergeBody)
	}

	// RequestReviewers strips leading @
	if err := p.RequestReviewers(ctx, testRepo, 101, []string{"@bob", " carol "}); err != nil {
		t.Fatalf("RequestReviewers failed: %v", err)
	}
	if revs, ok := gotReviewersBody["reviewers"].([]any); !ok || len(revs) != 2 || revs[0] != "bob" || revs[1] != "carol" {
		t.Fatalf("unexpected requested reviewers payload: %v", gotReviewersBody)
	}
}

func TestGitHubFriendlyErrors(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		headers    map[string]string
		body       string
		wantSubstr string
	}{
		{
			name:       "401 unauthorized",
			status:     http.StatusUnauthorized,
			body:       `{"message":"Bad credentials"}`,
			wantSubstr: "401",
		},
		{
			name:       "403 rate limit",
			status:     http.StatusForbidden,
			headers:    map[string]string{"X-RateLimit-Remaining": "0"},
			body:       `{"message":"API rate limit exceeded"}`,
			wantSubstr: "速率限制",
		},
		{
			name:       "403 SAML SSO",
			status:     http.StatusForbidden,
			headers:    map[string]string{"X-GitHub-SSO": "required; url=https://github.com/sso"},
			body:       `{"message":"Resource protected by organization SAML enforcement"}`,
			wantSubstr: "SAML SSO",
		},
		{
			name:       "404 not found",
			status:     http.StatusNotFound,
			body:       `{"message":"Not Found"}`,
			wantSubstr: "404",
		},
		{
			name:       "422 validation failed",
			status:     http.StatusUnprocessableEntity,
			body:       `{"message":"Validation Failed","errors":[{"resource":"PullRequest","field":"head","code":"invalid","message":"A pull request already exists"}]}`,
			wantSubstr: "A pull request already exists",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := p.CreatePR(context.Background(), testRepo, CreatePRParams{
				Title: "Test",
				Head:  "feat/a",
				Base:  "main",
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSubstr, err)
			}
		})
	}
}

func TestGitHubProviderListAndSetLabels(t *testing.T) {
	var putPayload map[string][]string
	p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/banmashushu/gode/labels":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"name":"do not merge","color":"d93f0b","description":"Block merge"},
				{"name":"ready","color":"0e8a16","description":"Ready to merge"}
			]`))
		case r.Method == http.MethodPut && r.URL.Path == "/repos/banmashushu/gode/issues/939/labels":
			if err := json.NewDecoder(r.Body).Decode(&putPayload); err != nil {
				t.Fatalf("decode PUT labels payload: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"name":"ready","color":"0e8a16","description":"Ready to merge"}]`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})

	repoLabels, err := p.ListRepoLabels(context.Background(), testRepo)
	if err != nil || len(repoLabels) != 2 || repoLabels[0].Name != "do not merge" || repoLabels[1].Description != "Ready to merge" {
		t.Fatalf("ListRepoLabels unexpected: %+v err=%v", repoLabels, err)
	}

	updated, err := p.SetPRLabels(context.Background(), testRepo, 939, []string{"ready", " ready "})
	if err != nil || len(updated) != 1 || updated[0].Name != "ready" {
		t.Fatalf("SetPRLabels unexpected: %+v err=%v", updated, err)
	}
	if len(putPayload["labels"]) != 1 || putPayload["labels"][0] != "ready" {
		t.Fatalf("expected deduplicated labels payload, got %+v", putPayload)
	}
}

func TestGitHubProviderUpdatePR(t *testing.T) {
	var patchPayload map[string]any
	p := newTestGitHubProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/repos/banmashushu/gode/pulls/939" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&patchPayload); err != nil {
			t.Fatalf("decode PATCH payload: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"node_id":"PR_939","number":939,"title":"[YAAS-24710] Updated title","state":"open"}`))
	})

	newTitle := "  [YAAS-24710] Updated title  "
	got, err := p.UpdatePR(context.Background(), testRepo, 939, UpdatePRParams{Title: &newTitle})
	if err != nil {
		t.Fatalf("UpdatePR error: %v", err)
	}
	if got.Title != "[YAAS-24710] Updated title" || patchPayload["title"] != "[YAAS-24710] Updated title" {
		t.Fatalf("unexpected updated PR: got=%+v payload=%+v", got, patchPayload)
	}
}
