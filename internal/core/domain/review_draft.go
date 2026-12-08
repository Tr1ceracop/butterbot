package domain

import (
	"errors"
	"fmt"
)

var (
	// ErrHeadMismatch: the local HEAD is not the merge request's head, so
	// the diff shown is not the one the forge anchors comments on.
	ErrHeadMismatch = errors.New("the local HEAD is not the merge request's head")
	// ErrEmptyReview: a comment review needs a comment or a summary.
	ErrEmptyReview = errors.New("nothing to submit: no drafts and no summary")
	ErrNoSuchDraft = errors.New("no such draft")
	// ErrNoReplies: the forge does not thread replies to the comment.
	ErrNoReplies = errors.New("the forge has no replies to this comment")
	// ErrOutdatedReply: the forge would anchor a reply to the outdated
	// thread on the thread's old line number in the current diff.
	ErrOutdatedReply = errors.New("outdated threads on this forge can't be answered from butterbot; reply in the web UI")
	// ErrNotResolvable: the forge does not let the discussion be resolved.
	ErrNotResolvable = errors.New("the discussion cannot be resolved")
)

// ReviewDraft is a line comment, a reply, or a comment on the merge request
// as a whole of the user's review, visible only to the user until the
// review is submitted.
type ReviewDraft struct {
	// ID is the draft's ID where it is kept: on the forge or on this machine.
	ID      string
	Comment DraftComment
	// HeadSHA is the merge request's head the draft was written on, for a
	// draft kept on this machine; "" for one the forge keeps and anchors.
	HeadSHA string
}

// Stale tells a draft written on another head than headSHA, the merge
// request's current one: its lines may have changed since, so it is not
// submitted until saved again, which anchors it on the current head.
func (draft ReviewDraft) Stale(headSHA string) bool {
	return draft.HeadSHA != "" && draft.HeadSHA != headSHA
}

// NewDraftComment anchors body on diff lines of path, on the side of the
// last one: a removed line on the old side, any other on the new. The range
// is kept only when every line is on that side, else the comment is on the
// last line alone.
func NewDraftComment(path string, lines []DiffLine, body string) (DraftComment, error) {
	if len(lines) == 0 {
		return DraftComment{}, fmt.Errorf("%s: %w", path, ErrInvalidSelection)
	}
	last := lines[len(lines)-1]
	comment := DraftComment{Path: path, Side: SideNew, Line: last.NewNo, Body: body}
	excluded := LineRemoved
	if last.Kind == LineRemoved {
		comment.Side, comment.Line, excluded = SideOld, last.OldNo, LineAdded
	}
	for _, line := range lines {
		if line.Kind == excluded {
			return comment, nil
		}
	}
	first := lines[0].NewNo
	if comment.Side == SideOld {
		first = lines[0].OldNo
	}
	if first != comment.Line {
		comment.StartLine = first
	}
	return comment, nil
}
