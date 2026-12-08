package gitlabapi

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

type Version struct {
	Version  string `json:"version"`
	Revision string `json:"revision"`
}

type User struct {
	Username string `json:"username"`
	Name     string `json:"name"`
}

type DiffRefs struct {
	BaseSHA  string `json:"base_sha"`
	StartSHA string `json:"start_sha"`
	HeadSHA  string `json:"head_sha"`
}

type MergeRequest struct {
	ID              int       `json:"id"`
	IID             int       `json:"iid"`
	SourceProjectID int       `json:"source_project_id"`
	TargetProjectID int       `json:"target_project_id"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	State           string    `json:"state"`
	Author          User      `json:"author"`
	WebURL          string    `json:"web_url"`
	SourceBranch    string    `json:"source_branch"`
	TargetBranch    string    `json:"target_branch"`
	SHA             string    `json:"sha"`
	Draft           bool      `json:"draft"`
	DiffRefs        *DiffRefs `json:"diff_refs"`
}

type LinePosition struct {
	LineCode string `json:"line_code,omitempty"`
	// Type is "new" for an added line, "old" for a removed one, empty for context.
	Type    string `json:"type,omitempty"`
	OldLine *int   `json:"old_line,omitempty"`
	NewLine *int   `json:"new_line,omitempty"`
}

type LineRange struct {
	Start LinePosition `json:"start"`
	End   LinePosition `json:"end"`
}

// Position anchors a note on a diff. OldLine alone is a removed line, NewLine
// alone an added one, both an unchanged one.
type Position struct {
	BaseSHA      string     `json:"base_sha"`
	StartSHA     string     `json:"start_sha"`
	HeadSHA      string     `json:"head_sha"`
	PositionType string     `json:"position_type"`
	OldPath      string     `json:"old_path,omitempty"`
	NewPath      string     `json:"new_path,omitempty"`
	OldLine      *int       `json:"old_line,omitempty"`
	NewLine      *int       `json:"new_line,omitempty"`
	LineRange    *LineRange `json:"line_range,omitempty"`
}

type Note struct {
	ID         int       `json:"id"`
	Type       string    `json:"type"`
	Body       string    `json:"body"`
	Author     User      `json:"author"`
	CreatedAt  time.Time `json:"created_at"`
	System     bool      `json:"system"`
	Resolvable bool      `json:"resolvable"`
	Resolved   bool      `json:"resolved"`
	Position   *Position `json:"position"`
}

type Discussion struct {
	ID             string `json:"id"`
	IndividualNote bool   `json:"individual_note"`
	Notes          []Note `json:"notes"`
}

// Diff is one file of a merge request's diff; Diff holds its hunks, empty
// when GitLab collapsed or cut the file.
type Diff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	Diff        string `json:"diff"`
	NewFile     bool   `json:"new_file"`
	RenamedFile bool   `json:"renamed_file"`
	DeletedFile bool   `json:"deleted_file"`
}

// DraftNote is a draft note; DiscussionID is the discussion it replies to,
// "" for one that opens its own.
type DraftNote struct {
	ID           int       `json:"id"`
	Note         string    `json:"note"`
	Position     *Position `json:"position"`
	DiscussionID string    `json:"discussion_id"`
}

// NewDraftNote is a draft note to create: a reply to the discussion of
// InReplyToDiscussionID, else on Position's line, else on the merge
// request as a whole.
type NewDraftNote struct {
	Note                  string    `json:"note"`
	Position              *Position `json:"position,omitempty"`
	InReplyToDiscussionID string    `json:"in_reply_to_discussion_id,omitempty"`
}

// BulkPublish publishes the user's draft notes. ReviewerState is
// "requested_changes" or "reviewed"; GitLab falls back to "reviewed" when
// the user may not request changes, and versions without it ignore it.
type BulkPublish struct {
	Note          string `json:"note,omitempty"`
	ReviewerState string `json:"reviewer_state,omitempty"`
}

func (client *Client) Version(ctx context.Context) (Version, error) {
	var version Version
	err := client.get(ctx, "/version", nil, &version)
	return version, err
}

func mergeRequestsPath(projectPath string) string {
	return "/projects/" + ProjectID(projectPath) + "/merge_requests"
}

func mergeRequestPath(projectPath string, mergeRequestIID int) string {
	return fmt.Sprintf("%s/%d", mergeRequestsPath(projectPath), mergeRequestIID)
}

// OpenMergeRequests lists the project's open merge requests from sourceBranch, newest first.
func (client *Client) OpenMergeRequests(ctx context.Context, projectPath, sourceBranch string) ([]MergeRequest, error) {
	query := url.Values{"source_branch": {sourceBranch}, "state": {"opened"}}
	return getAll[MergeRequest](ctx, client, mergeRequestsPath(projectPath), query)
}

// MergeRequest reads one merge request. Unlike the listings, it carries diff_refs.
func (client *Client) MergeRequest(ctx context.Context, projectPath string, mergeRequestIID int) (MergeRequest, error) {
	var mergeRequest MergeRequest
	err := client.get(ctx, mergeRequestPath(projectPath, mergeRequestIID), nil, &mergeRequest)
	return mergeRequest, err
}

// CommitMergeRequests lists the merge requests, in any state, whose commits
// include sha.
func (client *Client) CommitMergeRequests(ctx context.Context, projectPath, sha string) ([]MergeRequest, error) {
	path := "/projects/" + ProjectID(projectPath) + "/repository/commits/" + url.PathEscape(sha) + "/merge_requests"
	return getAll[MergeRequest](ctx, client, path, nil)
}

func (client *Client) Discussions(ctx context.Context, projectPath string, mergeRequestIID int) ([]Discussion, error) {
	return getAll[Discussion](ctx, client, mergeRequestPath(projectPath, mergeRequestIID)+"/discussions", nil)
}

func (client *Client) Diffs(ctx context.Context, projectPath string, mergeRequestIID int) ([]Diff, error) {
	return getAll[Diff](ctx, client, mergeRequestPath(projectPath, mergeRequestIID)+"/diffs", nil)
}

func (client *Client) CreateDraftNote(ctx context.Context, projectPath string, mergeRequestIID int, draft NewDraftNote) (DraftNote, error) {
	var created DraftNote
	err := client.post(ctx, mergeRequestPath(projectPath, mergeRequestIID)+"/draft_notes", draft, &created)
	return created, err
}

// DraftNotes lists the user's draft notes on the merge request.
func (client *Client) DraftNotes(ctx context.Context, projectPath string, mergeRequestIID int) ([]DraftNote, error) {
	return getAll[DraftNote](ctx, client, mergeRequestPath(projectPath, mergeRequestIID)+"/draft_notes", nil)
}

func (client *Client) UpdateDraftNote(ctx context.Context, projectPath string, mergeRequestIID, draftNoteID int, note string) (DraftNote, error) {
	var updated DraftNote
	path := fmt.Sprintf("%s/draft_notes/%d", mergeRequestPath(projectPath, mergeRequestIID), draftNoteID)
	err := client.put(ctx, path, map[string]string{"note": note}, &updated)
	return updated, err
}

func (client *Client) DeleteDraftNote(ctx context.Context, projectPath string, mergeRequestIID, draftNoteID int) error {
	return client.delete(ctx, fmt.Sprintf("%s/draft_notes/%d", mergeRequestPath(projectPath, mergeRequestIID), draftNoteID))
}

func (client *Client) BulkPublishDraftNotes(ctx context.Context, projectPath string, mergeRequestIID int, publish BulkPublish) error {
	return client.post(ctx, mergeRequestPath(projectPath, mergeRequestIID)+"/draft_notes/bulk_publish", publish, nil)
}

// ResolveDiscussion resolves or unresolves a resolvable discussion.
func (client *Client) ResolveDiscussion(ctx context.Context, projectPath string, mergeRequestIID int, discussionID string, resolved bool) error {
	path := mergeRequestPath(projectPath, mergeRequestIID) + "/discussions/" + url.PathEscape(discussionID)
	return client.put(ctx, path, map[string]bool{"resolved": resolved}, nil)
}

// Approve approves the merge request; GitLab refuses with 409 when headSHA
// is no longer its head.
func (client *Client) Approve(ctx context.Context, projectPath string, mergeRequestIID int, headSHA string) error {
	body := map[string]string{}
	if headSHA != "" {
		body["sha"] = headSHA
	}
	return client.post(ctx, mergeRequestPath(projectPath, mergeRequestIID)+"/approve", body, nil)
}
