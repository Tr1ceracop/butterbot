package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// BranchHistorySource reads the commits a repo's checked-out branch adds to
// the branch it is to be merged into.
type BranchHistorySource interface {
	// History compares the repo's HEAD with target: a branch as a forge
	// names it, e.g. a merge request's target, which is looked up as
	// origin's remote-tracking branch first, then as a local branch, then as
	// any ref. An empty target is the upstream when that is another branch,
	// else the default branch (origin/HEAD, main, master). It fails with
	// domain.ErrNoCommits on an unborn HEAD and domain.ErrNoDefaultBranch
	// when no target is found.
	History(ctx context.Context, repo domain.WorkspaceRepo, target string) (domain.BranchHistory, error)
	// Compare relates the repo's commit local to remote, a merge request's
	// head: domain.HeadNotFetched when the repo lacks remote, else whether
	// local is it, ahead of, behind or diverged from it, with the commits
	// of local that remote lacks and the count of those local lacks.
	Compare(ctx context.Context, repo domain.WorkspaceRepo, local, remote string) (domain.HeadComparison, error)
}
