package domain

import (
	"errors"
	"time"
)

var (
	// ErrNoCommits: HEAD is unborn, so the branch has nothing to review.
	ErrNoCommits = errors.New("the branch has no commits yet")
	// ErrNoSuchCommit: the commit is not one of the reviewed branch's.
	ErrNoSuchCommit = errors.New("no such commit on the reviewed branch")
	ErrNoSuchRepo   = errors.New("no such repo in the workspace")
)

type Commit struct {
	SHA string
	// Parent is what the commit's own changes are diffed from: its first
	// parent, or the empty tree for a root commit.
	Parent     string
	Subject    string
	Author     string
	AuthoredAt time.Time
}

// BranchHistory is what a repo's checked-out branch adds to the branch it
// is to be merged into. Only commits count, not the worktree.
type BranchHistory struct {
	Repo WorkspaceRepo
	// Target is the ref the branch is compared with, e.g. origin/main.
	Target string
	// Base is the merge base of Target and Head; the empty tree when they
	// share no commit.
	Base string
	Head string
	// Commits are Base..Head, oldest first.
	Commits []Commit
}

// Commit finds one of the history's commits by its full SHA.
func (history BranchHistory) Commit(sha string) (Commit, bool) {
	for _, commit := range history.Commits {
		if commit.SHA == sha {
			return commit, true
		}
	}
	return Commit{}, false
}

// HeadRelation is how a repo's HEAD relates to the head its merge request
// was pushed with.
type HeadRelation int

const (
	// HeadUnknown: no merge request, or git could not tell.
	HeadUnknown HeadRelation = iota
	HeadPushed
	HeadAhead
	HeadBehind
	HeadDiverged
	// HeadNotFetched: the repo lacks the merge request's head commit.
	HeadNotFetched
)

type HeadComparison struct {
	Relation HeadRelation
	// Unpushed are the local commits the merge request's head lacks.
	Unpushed []string
	// Behind counts the merge request's commits the local HEAD lacks.
	Behind int
}
