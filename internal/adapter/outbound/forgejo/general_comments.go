package forgejo

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
)

// GeneralComments reads the pull request's conversation: its comments and
// the summaries of its published reviews. Forgejo has no replies there, so
// each is a discussion of one comment.
func (forge *Forge) GeneralComments(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.GeneralComment, error) {
	client, owner, repoName, err := forge.mergeRequestClient(ctx, mergeRequest)
	if err != nil {
		return nil, err
	}
	comments, err := client.IssueComments(ctx, owner, repoName, mergeRequest.Number)
	if err != nil {
		return nil, authError(err)
	}
	reviews, err := client.PullReviews(ctx, owner, repoName, mergeRequest.Number)
	if err != nil {
		return nil, authError(err)
	}
	general := make([]domain.GeneralComment, 0, len(comments)+len(reviews))
	for _, comment := range comments {
		general = append(general, domain.GeneralComment{
			ID:       "comment " + strconv.FormatInt(comment.ID, 10),
			Comments: []domain.ThreadComment{{ID: strconv.FormatInt(comment.ID, 10), Author: login(comment.User), Body: comment.Body, CreatedAt: comment.CreatedAt}},
		})
	}
	for _, review := range reviews {
		verdict, published := reviewVerdict(review.State)
		if !published || strings.TrimSpace(review.Body) == "" {
			continue
		}
		general = append(general, domain.GeneralComment{
			ID:       "review " + strconv.FormatInt(review.ID, 10),
			Verdict:  verdict,
			Comments: []domain.ThreadComment{{ID: strconv.FormatInt(review.ID, 10), Author: login(review.User), Body: review.Body, CreatedAt: review.SubmittedAt}},
		})
	}
	slices.SortStableFunc(general, func(left, right domain.GeneralComment) int {
		return openedAt(left).Compare(openedAt(right))
	})
	return general, nil
}

// reviewVerdict names a published review's verdict; a pending review or a
// review request is not published.
func reviewVerdict(state string) (string, bool) {
	switch state {
	case forgejoapi.ReviewStateApproved:
		return "approved", true
	case forgejoapi.ReviewStateRequestChanges:
		return "requested changes", true
	case forgejoapi.ReviewStateComment:
		return "reviewed", true
	}
	return "", false
}

func login(user *forgejoapi.User) string {
	if user == nil {
		return ""
	}
	return user.Login
}

func openedAt(comment domain.GeneralComment) time.Time {
	if len(comment.Comments) == 0 {
		return time.Time{}
	}
	return comment.Comments[0].CreatedAt
}
