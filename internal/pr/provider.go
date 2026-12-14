package pr

import "context"

// Provider defines the hosting-platform interface for Pull Request operations.
type Provider interface {
	Name() string
	Viewer(ctx context.Context) (User, error)
	AuthStatus(ctx context.Context) AuthStatus
	ListPRs(ctx context.Context, repo RepoRef, opts ListOptions) ([]PullRequest, error)
	FindBranchPR(ctx context.Context, repo RepoRef, headBranch string) (*PullRequest, error)
	GetPRDetail(ctx context.Context, repo RepoRef, number int) (*PRDetail, error)
	GetCheckLog(ctx context.Context, repo RepoRef, check CheckRun) (string, error)
	CreatePR(ctx context.Context, repo RepoRef, p CreatePRParams) (*PullRequest, error)
	UpdatePR(ctx context.Context, repo RepoRef, prNumber int, p UpdatePRParams) (*PullRequest, error)
	AddComment(ctx context.Context, repo RepoRef, prNumber int, prNodeID, body string) (*Comment, error)
	ReplyToThread(ctx context.Context, repo RepoRef, prNumber int, threadID string, replyToCommentID int64, body string) (*Comment, error)
	AddInlineComment(ctx context.Context, repo RepoRef, p AddInlineCommentParams) (*ReviewThread, error)
	ResolveThread(ctx context.Context, repo RepoRef, threadID string, resolve bool) error
	SubmitReview(ctx context.Context, repo RepoRef, p SubmitReviewParams) error
	MergePR(ctx context.Context, repo RepoRef, p MergeParams) error
	RequestReviewers(ctx context.Context, repo RepoRef, prNumber int, logins []string) error
	ListRepoLabels(ctx context.Context, repo RepoRef) ([]Label, error)
	SetPRLabels(ctx context.Context, repo RepoRef, prNumber int, labels []string) ([]Label, error)
}
