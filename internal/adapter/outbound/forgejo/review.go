package forgejo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
)

// PostReview publishes the review with the comments in one request, on the
// merge request's head. Forgejo keeps no drafts privately: a pending
// review shows in the pull request's timeline at once. Forgejo refuses a
// comment or a change request without a body even with comments, so an
// empty summary becomes a count of them.
func (forge *Forge) PostReview(ctx context.Context, mergeRequest domain.MergeRequest, review domain.ForgeReview, comments []domain.DraftComment) error {
	event, err := reviewEvent(review.Verdict)
	if err != nil {
		return err
	}
	for _, comment := range comments {
		if comment.Line <= 0 {
			return fmt.Errorf("forgejo: comment on %s has no line", comment.Path)
		}
	}
	pull, err := forge.pullRequestAPI(ctx, mergeRequest)
	if err != nil {
		return err
	}
	body := review.Body
	if strings.TrimSpace(body) == "" && review.Verdict != domain.VerdictApprove && len(comments) > 0 {
		body = commentsSummary(len(comments))
	}
	options := forgejoapi.CreatePullReviewOptions{Event: event, Body: body, CommitID: mergeRequest.HeadSHA}
	for _, comment := range comments {
		options.Comments = append(options.Comments, reviewComment(comment))
	}
	_, err = pull.client.CreatePullReview(ctx, pull.owner, pull.repoName, pull.number, options)
	return refusal(err)
}

func commentsSummary(count int) string {
	if count == 1 {
		return "1 comment on the diff."
	}
	return strconv.Itoa(count) + " comments on the diff."
}

func reviewEvent(verdict domain.ReviewVerdict) (string, error) {
	switch verdict {
	case domain.VerdictComment:
		return forgejoapi.ReviewStateComment, nil
	case domain.VerdictApprove:
		return forgejoapi.ReviewStateApproved, nil
	case domain.VerdictRequestChanges:
		return forgejoapi.ReviewStateRequestChanges, nil
	}
	return "", fmt.Errorf("forgejo: unknown review verdict %d", verdict)
}

// reviewComment anchors on Line alone: Forgejo has no line ranges.
func reviewComment(comment domain.DraftComment) forgejoapi.CreatePullReviewComment {
	created := forgejoapi.CreatePullReviewComment{Path: comment.Path, Body: comment.Body}
	if comment.Side == domain.SideOld {
		created.OldPosition = comment.Line
	} else {
		created.NewPosition = comment.Line
	}
	return created
}

// refusal keeps only Forgejo's reason when it refuses a review with 422,
// e.g. approving one's own pull request.
func refusal(err error) error {
	statusError, isStatus := errors.AsType[*forgejoapi.StatusError](err)
	if isStatus && statusError.StatusCode == http.StatusUnprocessableEntity && statusError.Message != "" {
		return errors.New("forgejo refused: " + statusError.Message)
	}
	return authError(err)
}
