package pr

import (
	"regexp"
	"strconv"
	"time"
)

// State represents the normalized lifecycle state of a Pull Request.
type State string

const (
	StateOpen   State = "open"
	StateClosed State = "closed"
	StateMerged State = "merged"
	StateDraft  State = "draft"
)

// FilterState controls which PR lifecycle states are requested when listing PRs.
type FilterState string

const (
	FilterOpen   FilterState = "open"
	FilterClosed FilterState = "closed"
	FilterMerged FilterState = "merged"
	FilterAll    FilterState = "all"
)

// ReviewDecision represents the review status of a PR or an individual reviewer.
type ReviewDecision string

const (
	ReviewApproved         ReviewDecision = "APPROVED"
	ReviewChangesRequested ReviewDecision = "CHANGES_REQUESTED"
	ReviewCommented        ReviewDecision = "COMMENTED"
	ReviewPending          ReviewDecision = "PENDING"
)

// Review event constants used when submitting a PR review.
const (
	ReviewEventApprove        = "APPROVE"
	ReviewEventRequestChanges = "REQUEST_CHANGES"
	ReviewEventComment        = "COMMENT"
)

// MergeMethod specifies the GitHub merge strategy for merging a Pull Request.
type MergeMethod string

const (
	MergeSquash MergeMethod = "squash"
	MergeCommit MergeMethod = "merge"
	MergeRebase MergeMethod = "rebase"
)

// RepoRef identifies a hosted Git repository parsed from a local Git remote.
type RepoRef struct {
	Provider  string
	Host      string
	HostAlias string
	Owner     string
	Repo      string
	Remote    string
}

// User represents a code-hosting platform user.
type User struct {
	Login     string
	Name      string
	AvatarURL string
}

// Label represents a Pull Request label.
type Label struct {
	Name        string
	Color       string
	Description string
}

// Reviewer pairs a user with their latest review decision on a PR.
type Reviewer struct {
	User  User
	State ReviewDecision
}

// ChecksSummary aggregates CI check statuses for a PR head commit.
type ChecksSummary struct {
	Pass    int
	Fail    int
	Pending int
	Total   int
}

// CheckRun represents a single CI check run or commit status context.
type CheckRun struct {
	ID         string
	Name       string
	Status     string
	Conclusion string
	Duration   string
	DetailsURL string
	Summary    string
	JobID      int64
}

// PRCommit represents a commit included in a Pull Request.
type PRCommit struct {
	SHA        string
	ShortSHA   string
	Message    string
	Author     string
	AuthoredAt string
	Additions  int
	Deletions  int
}

// PRFile represents a changed file in a Pull Request along with its unified diff patch.
type PRFile struct {
	Path         string
	PreviousPath string
	Status       string
	Additions    int
	Deletions    int
	Patch        string
}

// Comment represents an issue comment, review summary, or review thread comment.
type Comment struct {
	ID         string
	DatabaseID int64
	Author     User
	Body       string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	IsPending  bool
	URL        string
}

// ReviewThread represents an inline diff review thread on a Pull Request.
type ReviewThread struct {
	ID           string
	ReviewID     string
	Path         string
	Line         int
	StartLine    int
	OriginalLine int
	Side         string
	IsResolved   bool
	IsOutdated   bool
	IsPending    bool
	Comments     []Comment
}

// PullRequest contains summary and metadata fields for a Pull Request.
type PullRequest struct {
	ID              string
	Number          int
	Title           string
	Body            string
	State           State
	IsDraft         bool
	Author          User
	HeadRef         string
	HeadSHA         string
	HeadRepoOwner   string
	BaseRef         string
	BaseSHA         string
	URL             string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	MergedAt        *time.Time
	Additions       int
	Deletions       int
	ChangedFiles    int
	Mergeable       string
	ReviewDecision  ReviewDecision
	ReviewRequested bool
	IsMine          bool
	Labels          []Label
	Reviewers       []Reviewer
	ChecksSummary   ChecksSummary
	CommentCount    int
}

// PRDetail contains full details for a Pull Request including commits, files,
// inline review threads, timeline comments, and CI check runs.
type PRDetail struct {
	PR              PullRequest
	Commits         []PRCommit
	Files           []PRFile
	Threads         []ReviewThread
	Timeline        []Comment
	Checks          []CheckRun
	PendingReviewID string
}

// ListOptions configures PR list queries and client-side filters.
type ListOptions struct {
	State           FilterState
	Limit           int
	Query           string
	OnlyMine        bool
	ReviewRequested bool
	Author          string
}

// CreatePRParams configures creation of a new Pull Request.
type CreatePRParams struct {
	Title               string
	Body                string
	Head                string
	Base                string
	Draft               bool
	MaintainerCanModify *bool
}

// UpdatePRParams configures updating mutable fields on an existing Pull Request.
type UpdatePRParams struct {
	Title *string
	Body  *string
}

// AddInlineCommentParams configures creating an inline review comment or
// pending review thread on a Pull Request diff.
type AddInlineCommentParams struct {
	PRNumber        int
	PRNodeID        string
	PendingReviewID string
	CommitSHA       string
	Path            string
	Line            int
	StartLine       int
	Side            string
	StartSide       string
	Body            string
	AsPending       bool
}

// PendingDraftComment represents a locally drafted inline review comment to be
// submitted atomically in SubmitReviewParams.
type PendingDraftComment struct {
	Path      string
	Line      int
	StartLine int
	Side      string
	StartSide string
	Body      string
}

// SubmitReviewParams configures submitting a PR review (either finalizing an
// existing GraphQL PENDING review or posting a new review with optional batched
// inline comments via REST).
type SubmitReviewParams struct {
	PRNumber        int
	PRNodeID        string
	PendingReviewID string
	CommitSHA       string
	Event           string
	Body            string
	Comments        []PendingDraftComment
}

// MergeParams configures merging a Pull Request.
type MergeParams struct {
	PRNumber      int
	Method        MergeMethod
	CommitTitle   string
	CommitMessage string
	SHA           string
}

// AuthStatus describes the resolved authentication status for a provider/host.
type AuthStatus struct {
	Authenticated bool
	Source        string
	Host          string
	APIBaseURL    string
	User          User
	Error         string
}

var prNumberPattern = regexp.MustCompile(`(?i)\bmerge\s+pull\s+request\s+#(\d+)\b|\(#(\d+)\)`)

// ExtractPRNumbers extracts deduplicated Pull Request numbers referenced in
// commit subjects (e.g. "Merge pull request #123 from ..." or "feat: foo (#456)")
// in order of appearance.
func ExtractPRNumbers(text string) []int {
	if text == "" {
		return nil
	}
	matches := prNumberPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(matches))
	nums := make([]int, 0, len(matches))
	for _, m := range matches {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return nil
	}
	return nums
}
