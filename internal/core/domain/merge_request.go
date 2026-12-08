package domain

import (
	"errors"
	"time"
)

var (
	// ErrNoMergeRequest: the forge has no open merge request for the repo's HEAD.
	ErrNoMergeRequest = errors.New("no open merge request for HEAD")
	// ErrMergeRequestNotChosen: several open merge requests match HEAD and
	// none was chosen.
	ErrMergeRequestNotChosen = errors.New("several open merge requests match HEAD: none chosen")
	// ErrUnknownForge: the repo's remote is on no forge the source knows.
	ErrUnknownForge = errors.New("the remote is on no known forge")
	// ErrNoForgeToken: the forge is known but no token to reach it is set.
	ErrNoForgeToken = errors.New("no access token for the forge")
	// ErrForgeAuth: the forge rejected the token (401 or 403).
	ErrForgeAuth = errors.New("the forge rejected the access token")
	// ErrForgeConfig: the configuration of the forges cannot be read.
	ErrForgeConfig = errors.New("invalid forge configuration")
)

// ForgeHostError is a failure on the forge at the remote's Host, e.g. an
// ErrUnknownForge naming the host that is not configured.
type ForgeHostError struct {
	Host string
	Err  error
}

func (hostError *ForgeHostError) Error() string {
	return hostError.Host + ": " + hostError.Err.Error()
}

func (hostError *ForgeHostError) Unwrap() error {
	return hostError.Err
}

// MergeRequest is an open merge (pull) request found for the commit
// checked out in a workspace repo.
type MergeRequest struct {
	// Forge names the adapter that found it, e.g. "forgejo" or "gitlab".
	Forge string
	// APIBase is the instance URL the adapter reached the forge's API under,
	// e.g. "https://codeberg.org"; later calls on the merge request use it.
	APIBase string
	// Project is the forge's path of the target repo, e.g. "owner/repo".
	Project      string
	Number       int
	Title        string
	Description  string
	Author       string
	WebURL       string
	SourceBranch string
	TargetBranch string
	// BaseSHA is the merge base of source and target the forge diffs from,
	// StartSHA the target's head and HeadSHA the source's head, as the forge
	// last saw them. Comments are anchored to these.
	BaseSHA  string
	StartSHA string
	HeadSHA  string
	// State is the forge's state, normalised to "open", "closed" or "merged".
	State string
	Draft bool
}

// MergeRequestCandidate is an open merge request found for a repo's HEAD
// and how HEAD relates to its head.
type MergeRequestCandidate struct {
	MergeRequest MergeRequest
	Comparison   HeadComparison
}

type DiffSide int

const (
	SideNew DiffSide = iota
	// SideOld anchors on a removed line, numbered in the old file.
	SideOld
)

// ThreadComment is one comment of a thread, the first one opening it.
type ThreadComment struct {
	ID        string
	Author    string
	Body      string
	CreatedAt time.Time
}

// Thread is a discussion on a line of a merge request's diff.
type Thread struct {
	ID   string
	Path string
	Side DiffSide
	// StartLine..Line is the discussed range, numbered in the side's
	// version of the file; StartLine is 0 for a single line.
	StartLine int
	Line      int
	// Commit is the head the thread was anchored on.
	Commit string
	// Outdated marks a thread whose lines changed since it was anchored, so
	// Line need not match the current diff.
	Outdated bool
	// NoReplies: the forge takes no reply to the thread from butterbot,
	// e.g. Forgejo to an outdated one (ErrOutdatedReply).
	NoReplies bool
	Resolved  bool
	// Resolvable: the forge lets the thread be resolved and unresolved.
	Resolvable bool
	Comments   []ThreadComment
	// Hunk is the unified diff hunk the forge stored with the thread, as
	// the lines looked when it was made; "" when the forge keeps none.
	Hunk string
}

// GeneralComment is a discussion on the merge request as a whole, not on
// a line: a comment with its replies, or the summary of a published review.
type GeneralComment struct {
	ID string
	// Verdict is a review summary's, e.g. "approved" or "requested
	// changes"; "" on a plain comment.
	Verdict    string
	Resolved   bool
	Resolvable bool
	// Replyable: the forge threads replies to it; Forgejo has no replies
	// to comments not on a line.
	Replyable bool
	// Comments are the opening comment and its replies, oldest first.
	Comments []ThreadComment
}

// DraftComment is a line comment not yet published, anchored on the merge
// request's whole diff (BaseSHA..HeadSHA), or a reply to a discussion.
type DraftComment struct {
	// ReplyTo is the ID of the Thread or GeneralComment the draft answers,
	// "" for one that opens a thread. A reply keeps its thread's lines,
	// for a forge that groups replies by line; one to a general comment
	// has none.
	ReplyTo string
	Path    string
	Side    DiffSide
	// StartLine..Line is the commented range in the side's version; StartLine
	// is 0 for a single line. Forges without ranges anchor on Line.
	StartLine int
	Line      int
	Body      string
}

// Reply is a draft answering the thread, on its lines.
func (thread Thread) Reply(body string) DraftComment {
	return DraftComment{ReplyTo: thread.ID, Path: thread.Path, Side: thread.Side, StartLine: thread.StartLine, Line: thread.Line, Body: body}
}

func (general GeneralComment) Reply(body string) DraftComment {
	return DraftComment{ReplyTo: general.ID, Body: body}
}

type ReviewVerdict int

const (
	VerdictComment ReviewVerdict = iota
	VerdictApprove
	VerdictRequestChanges
)

// ForgeReview finishes the user's review: its drafts are published with the
// summary Body and the verdict.
type ForgeReview struct {
	Verdict ReviewVerdict
	Body    string
}
