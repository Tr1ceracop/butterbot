package forgejo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
)

// errNoResolveAPI: Forgejo releases up to v17 resolve conversations only
// in the web UI; their API answers 404.
var errNoResolveAPI = errors.New("forgejo: this instance's API cannot resolve threads (Forgejo after v17 can), or the thread is gone")

// SetResolved marks a line thread's conversation through its first
// comment. Comments not on a line have no conversation to resolve.
func (forge *Forge) SetResolved(ctx context.Context, mergeRequest domain.MergeRequest, threadID string, resolved bool) error {
	commentID, err := strconv.ParseInt(threadID, 10, 64)
	if err != nil {
		return fmt.Errorf("%s: %w", threadID, domain.ErrNotResolvable)
	}
	pull, err := forge.pullRequestAPI(ctx, mergeRequest)
	if err != nil {
		return err
	}
	err = pull.client.ResolvePullReviewConversation(ctx, pull.owner, pull.repoName, commentID, resolved)
	statusError, isStatus := errors.AsType[*forgejoapi.StatusError](err)
	switch {
	case !isStatus:
		return err
	case statusError.StatusCode == http.StatusNotFound:
		return errNoResolveAPI
	case statusError.StatusCode == http.StatusForbidden && statusError.Message != "":
		// 403 here is Forgejo's permission rule, not a rejected token.
		return errors.New("forgejo refused: " + statusError.Message)
	}
	return refusal(err)
}
