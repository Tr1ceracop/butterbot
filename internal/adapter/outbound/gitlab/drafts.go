package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitlabapi"
)

// Drafts are all the user's draft notes, as Submit publishes them: on
// lines, replies to discussions, and ones opening a discussion on the
// merge request as a whole, e.g. made in the web UI, which have neither a
// line nor ReplyTo.
func (adapter *Adapter) Drafts(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.ReviewDraft, error) {
	client, err := adapter.clientFor(ctx, mergeRequest)
	if err != nil {
		return nil, err
	}
	notes, err := client.DraftNotes(ctx, mergeRequest.Project, mergeRequest.Number)
	if err != nil {
		return nil, authError(err)
	}
	drafts := make([]domain.ReviewDraft, 0, len(notes))
	for _, note := range notes {
		drafts = append(drafts, toDraft(note))
	}
	return drafts, nil
}

func (adapter *Adapter) CreateDraft(ctx context.Context, mergeRequest domain.MergeRequest, comment domain.DraftComment) (domain.ReviewDraft, error) {
	if comment.ReplyTo != "" {
		return adapter.createReply(ctx, mergeRequest, comment)
	}
	if mergeRequest.BaseSHA == "" || mergeRequest.StartSHA == "" || mergeRequest.HeadSHA == "" {
		// GitLab accepts a position without them but then shows the note as a general comment.
		return domain.ReviewDraft{}, fmt.Errorf("merge request !%d lacks its diff refs; reload the review", mergeRequest.Number)
	}
	client, err := adapter.clientFor(ctx, mergeRequest)
	if err != nil {
		return domain.ReviewDraft{}, err
	}
	diffs, err := client.Diffs(ctx, mergeRequest.Project, mergeRequest.Number)
	if err != nil {
		return domain.ReviewDraft{}, fmt.Errorf("read merge request diff: %w", authError(err))
	}
	note := gitlabapi.NewDraftNote{Note: comment.Body, Position: position(mergeRequest, diffs, comment)}
	created, err := client.CreateDraftNote(ctx, mergeRequest.Project, mergeRequest.Number, note)
	if err != nil {
		return domain.ReviewDraft{}, fmt.Errorf("create draft note: %w", authError(err))
	}
	if created.Position == nil {
		created.Position = note.Position
	}
	return toDraft(created), nil
}

// createReply adds a draft note to the discussion, which keeps its own
// position, on a line or not.
func (adapter *Adapter) createReply(ctx context.Context, mergeRequest domain.MergeRequest, comment domain.DraftComment) (domain.ReviewDraft, error) {
	client, err := adapter.clientFor(ctx, mergeRequest)
	if err != nil {
		return domain.ReviewDraft{}, err
	}
	note := gitlabapi.NewDraftNote{Note: comment.Body, InReplyToDiscussionID: comment.ReplyTo}
	created, err := client.CreateDraftNote(ctx, mergeRequest.Project, mergeRequest.Number, note)
	if err != nil {
		return domain.ReviewDraft{}, fmt.Errorf("create draft reply: %w", authError(err))
	}
	if created.DiscussionID == "" {
		created.DiscussionID = comment.ReplyTo
	}
	return toDraft(created), nil
}

// SetResolved resolves a discussion, on a line or not. GitLab answers 403
// when the user may not resolve it, which is no rejected token.
func (adapter *Adapter) SetResolved(ctx context.Context, mergeRequest domain.MergeRequest, threadID string, resolved bool) error {
	client, err := adapter.clientFor(ctx, mergeRequest)
	if err != nil {
		return err
	}
	err = client.ResolveDiscussion(ctx, mergeRequest.Project, mergeRequest.Number, threadID, resolved)
	if apiError, isAPI := errors.AsType[*gitlabapi.APIError](err); isAPI && apiError.StatusCode == http.StatusForbidden {
		return fmt.Errorf("gitlab refused: %s: %w", apiError.Message, domain.ErrNotResolvable)
	}
	return authError(err)
}

func (adapter *Adapter) UpdateDraft(ctx context.Context, mergeRequest domain.MergeRequest, id, body string) error {
	client, draftID, err := adapter.draftClient(ctx, mergeRequest, id)
	if err != nil {
		return err
	}
	_, err = client.UpdateDraftNote(ctx, mergeRequest.Project, mergeRequest.Number, draftID, body)
	return draftError(err, id)
}

func (adapter *Adapter) DeleteDraft(ctx context.Context, mergeRequest domain.MergeRequest, id string) error {
	client, draftID, err := adapter.draftClient(ctx, mergeRequest, id)
	if err != nil {
		return err
	}
	return draftError(client.DeleteDraftNote(ctx, mergeRequest.Project, mergeRequest.Number, draftID), id)
}

// Submit adds the summary as a draft note on the merge request, then
// publishes all the user's drafts at once. Request changes rides on the
// publish as reviewer_state; approving is a separate call after it. When
// the publish fails, the summary's draft is deleted again, so a retry adds
// no duplicate.
func (adapter *Adapter) Submit(ctx context.Context, mergeRequest domain.MergeRequest, review domain.ForgeReview) error {
	client, err := adapter.clientFor(ctx, mergeRequest)
	if err != nil {
		return err
	}
	pending, err := client.DraftNotes(ctx, mergeRequest.Project, mergeRequest.Number)
	if err != nil {
		return authError(err)
	}
	var summaryID int
	if review.Body != "" {
		summary, err := client.CreateDraftNote(ctx, mergeRequest.Project, mergeRequest.Number, gitlabapi.NewDraftNote{Note: review.Body})
		if err != nil {
			return fmt.Errorf("create draft note: %w", authError(err))
		}
		summaryID = summary.ID
	}
	if len(pending) > 0 || summaryID != 0 || review.Verdict != domain.VerdictApprove {
		publish := gitlabapi.BulkPublish{ReviewerState: reviewerState(review.Verdict)}
		if err := client.BulkPublishDraftNotes(ctx, mergeRequest.Project, mergeRequest.Number, publish); err != nil {
			err = fmt.Errorf("publish draft notes: %w", authError(err))
			if summaryID != 0 {
				if deleteErr := client.DeleteDraftNote(ctx, mergeRequest.Project, mergeRequest.Number, summaryID); deleteErr != nil {
					err = errors.Join(err, fmt.Errorf("delete the summary's draft note %d: %w", summaryID, deleteErr))
				}
			}
			return err
		}
	}
	if review.Verdict == domain.VerdictApprove {
		if err := client.Approve(ctx, mergeRequest.Project, mergeRequest.Number, mergeRequest.HeadSHA); err != nil {
			return fmt.Errorf("comments published, approval failed: %w", authError(err))
		}
	}
	return nil
}

func reviewerState(verdict domain.ReviewVerdict) string {
	switch verdict {
	case domain.VerdictRequestChanges:
		return "requested_changes"
	case domain.VerdictComment:
		return "reviewed"
	}
	return ""
}

func (adapter *Adapter) draftClient(ctx context.Context, mergeRequest domain.MergeRequest, id string) (*gitlabapi.Client, int, error) {
	draftID, err := strconv.Atoi(id)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", id, domain.ErrNoSuchDraft)
	}
	client, err := adapter.clientFor(ctx, mergeRequest)
	return client, draftID, err
}

func toDraft(note gitlabapi.DraftNote) domain.ReviewDraft {
	anchor, _ := anchorOf(note.Position)
	anchor.Body, anchor.ReplyTo = note.Note, note.DiscussionID
	return domain.ReviewDraft{ID: strconv.Itoa(note.ID), Comment: anchor}
}

func draftError(err error, id string) error {
	if errors.Is(err, gitlabapi.ErrNotFound) {
		return fmt.Errorf("%s: %w", id, domain.ErrNoSuchDraft)
	}
	return authError(err)
}

// position anchors a comment by GitLab's rules: an added line by new_line,
// a removed one by old_line, an unchanged one by both. A range gets a
// line_range with line codes when the file's hunks are known.
func position(mergeRequest domain.MergeRequest, diffs []gitlabapi.Diff, comment domain.DraftComment) *gitlabapi.Position {
	file := fileDiff(diffs, comment)
	end := locateLine(file.Diff, comment.Side, comment.Line)
	anchored := &gitlabapi.Position{
		BaseSHA:      mergeRequest.BaseSHA,
		StartSHA:     mergeRequest.StartSHA,
		HeadSHA:      mergeRequest.HeadSHA,
		PositionType: "text",
		OldPath:      file.OldPath,
		NewPath:      file.NewPath,
	}
	anchored.OldLine, anchored.NewLine = positionLines(end)
	if comment.StartLine > 0 && comment.StartLine < comment.Line && file.Diff != "" {
		start := locateLine(file.Diff, comment.Side, comment.StartLine)
		anchored.LineRange = &gitlabapi.LineRange{
			Start: linePosition(file.NewPath, start),
			End:   linePosition(file.NewPath, end),
		}
	}
	return anchored
}

func positionLines(line diffLine) (oldLine, newLine *int) {
	switch line.Kind {
	case lineAdded:
		return nil, &line.NewLine
	case lineRemoved:
		return &line.OldLine, nil
	case lineUnchanged:
		return &line.OldLine, &line.NewLine
	}
	if line.OldLine != 0 {
		return &line.OldLine, nil
	}
	return nil, &line.NewLine
}

func linePosition(path string, line diffLine) gitlabapi.LinePosition {
	oldLine, newLine := positionLines(line)
	linePosition := gitlabapi.LinePosition{LineCode: lineCode(path, line), OldLine: oldLine, NewLine: newLine}
	switch line.Kind {
	case lineAdded:
		linePosition.Type = "new"
	case lineRemoved:
		linePosition.Type = "old"
	}
	return linePosition
}

// fileDiff finds the commented file, matching its path on the comment's
// side first so a renamed file keeps both paths.
func fileDiff(diffs []gitlabapi.Diff, comment domain.DraftComment) gitlabapi.Diff {
	for _, diff := range diffs {
		if comment.Side == domain.SideNew && diff.NewPath == comment.Path || comment.Side == domain.SideOld && diff.OldPath == comment.Path {
			return diff
		}
	}
	for _, diff := range diffs {
		if diff.NewPath == comment.Path || diff.OldPath == comment.Path {
			return diff
		}
	}
	return gitlabapi.Diff{OldPath: comment.Path, NewPath: comment.Path}
}
