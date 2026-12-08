package forgejoapi

import "time"

type ServerVersion struct {
	Version string `json:"version"`
}

type User struct {
	ID       int64  `json:"id"`
	Login    string `json:"login"`
	FullName string `json:"full_name"`
}

type Repository struct {
	ID       int64       `json:"id"`
	FullName string      `json:"full_name"`
	Name     string      `json:"name"`
	Owner    *User       `json:"owner"`
	Fork     bool        `json:"fork"`
	Parent   *Repository `json:"parent"`
	HTMLURL  string      `json:"html_url"`
}

// BranchInfo is a pull request's base or head. Ref is the branch name,
// or "refs/pull/<n>/head" once the head branch is deleted; Label keeps the
// name. Repo is nil when the head's fork is deleted.
type BranchInfo struct {
	Label  string      `json:"label"`
	Ref    string      `json:"ref"`
	SHA    string      `json:"sha"`
	RepoID int64       `json:"repo_id"`
	Repo   *Repository `json:"repo"`
}

type PullRequest struct {
	ID        int64      `json:"id"`
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	State     string     `json:"state"`
	Draft     bool       `json:"draft"`
	User      *User      `json:"user"`
	HTMLURL   string     `json:"html_url"`
	Base      BranchInfo `json:"base"`
	Head      BranchInfo `json:"head"`
	MergeBase string     `json:"merge_base"`
	Merged    bool       `json:"merged"`
}

const (
	ReviewStateApproved       = "APPROVED"
	ReviewStatePending        = "PENDING"
	ReviewStateComment        = "COMMENT"
	ReviewStateRequestChanges = "REQUEST_CHANGES"
	ReviewStateRequestReview  = "REQUEST_REVIEW"
)

// PullReview is a review. Stale is set once the pull request's head moved
// past CommitID.
type PullReview struct {
	ID            int64     `json:"id"`
	User          *User     `json:"user"`
	Body          string    `json:"body"`
	CommitID      string    `json:"commit_id"`
	State         string    `json:"state"`
	Stale         bool      `json:"stale"`
	Official      bool      `json:"official"`
	Dismissed     bool      `json:"dismissed"`
	CommentsCount int       `json:"comments_count"`
	SubmittedAt   time.Time `json:"submitted_at"`
	HTMLURL       string    `json:"html_url"`
}

// PullReviewComment is a line comment of a review. Position is the line in
// the new file, OriginalPosition the line in the old file; the other is 0.
// CommitID is the commit that last changed a new-file line when the comment
// was made (git blame), or the head for old-file lines. DiffHunk is the diff
// around the line at that time, ending with the commented line.
type PullReviewComment struct {
	ID               int64     `json:"id"`
	ReviewID         int64     `json:"pull_request_review_id"`
	User             *User     `json:"user"`
	Resolver         *User     `json:"resolver"`
	Body             string    `json:"body"`
	Path             string    `json:"path"`
	CommitID         string    `json:"commit_id"`
	OriginalCommitID string    `json:"original_commit_id"`
	DiffHunk         string    `json:"diff_hunk"`
	Position         int       `json:"position"`
	OriginalPosition int       `json:"original_position"`
	HTMLURL          string    `json:"html_url"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// IssueComment is a comment in an issue's or pull request's conversation,
// not on a line of its diff.
type IssueComment struct {
	ID        int64     `json:"id"`
	User      *User     `json:"user"`
	Body      string    `json:"body"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CreatePullReviewOptions publishes a review at once, Event being
// ReviewStateApproved, ReviewStateComment or ReviewStateRequestChanges.
type CreatePullReviewOptions struct {
	Event    string                    `json:"event"`
	Body     string                    `json:"body"`
	CommitID string                    `json:"commit_id,omitempty"`
	Comments []CreatePullReviewComment `json:"comments,omitempty"`
}

// CreatePullReviewComment anchors on NewPosition (a line in the new file)
// or OldPosition (a line in the old file); the other stays 0.
type CreatePullReviewComment struct {
	Path        string `json:"path"`
	Body        string `json:"body"`
	NewPosition int    `json:"new_position,omitempty"`
	OldPosition int    `json:"old_position,omitempty"`
}
