// Package review holds the use case of reviewing a repo's checked-out
// branch: its commits since it left its target, their diffs, and the
// merge request of its HEAD with its threads.
package review

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type Dependencies struct {
	Workspace port.WorkspaceSource
	History   port.BranchHistorySource
	// Snapshots and DiffRenderer diff the repo's commits through the
	// snapshot store, which borrows the repo's objects.
	Snapshots    port.SnapshotStore
	DiffRenderer port.DiffRenderer
	// MergeRequests finds the branch's merge request; nil knows no forge.
	MergeRequests port.MergeRequestSource
	// Publisher keeps the user's drafts of the merge request and submits
	// them.
	Publisher port.ReviewPublisher
	Resolver  port.ThreadResolver
}

// mergeRequestTimeout bounds the lookup, which a slow forge must not turn
// into a review that never opens.
const mergeRequestTimeout = 15 * time.Second

type Service struct {
	dependencies Dependencies
}

var _ port.Review = (*Service)(nil)

func New(dependencies Dependencies) *Service {
	return &Service{dependencies: dependencies}
}

func (service *Service) Repos(ctx context.Context) ([]domain.WorkspaceRepo, error) {
	workspace, err := service.dependencies.Workspace.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	return workspace.Repos, nil
}

func (service *Service) Open(ctx context.Context, repoName string, options port.ReviewOptions) (port.BranchReview, error) {
	repos, err := service.Repos(ctx)
	if err != nil {
		return nil, err
	}
	var repo domain.WorkspaceRepo
	found := false
	for _, candidate := range repos {
		if candidate.Name == repoName {
			repo, found = candidate, true
		}
	}
	if !found {
		return nil, fmt.Errorf("%s: %w", repoName, domain.ErrNoSuchRepo)
	}
	mergeRequests, lookupErr := service.findMergeRequests(ctx, repo)
	var chosen *domain.MergeRequest
	if lookupErr == nil && len(mergeRequests) == 1 {
		chosen = &mergeRequests[0]
	}
	review, err := service.newReview(ctx, repo, options, mergeRequests, lookupErr, chosen)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", repoName, err)
	}
	return review, nil
}

func (service *Service) findMergeRequests(ctx context.Context, repo domain.WorkspaceRepo) ([]domain.MergeRequest, error) {
	if service.dependencies.MergeRequests == nil {
		return nil, domain.ErrUnknownForge
	}
	lookupCtx, cancel := context.WithTimeout(ctx, mergeRequestTimeout)
	defer cancel()
	return service.dependencies.MergeRequests.FindForHead(lookupCtx, repo)
}

// newReview reads the history, compared with the chosen merge request's
// target, and relates HEAD to each merge request's head. It peeks at the
// repo once: the snapshot store diffs only repos it has recorded, and the
// peek makes it borrow the repo's objects.
func (service *Service) newReview(ctx context.Context, repo domain.WorkspaceRepo, options port.ReviewOptions, mergeRequests []domain.MergeRequest, lookupErr error, chosen *domain.MergeRequest) (*branchReview, error) {
	history, err := service.history(ctx, repo, options.Target, chosen)
	if err != nil {
		return nil, err
	}
	if _, err := service.dependencies.Snapshots.Peek(ctx, repo); err != nil {
		return nil, err
	}
	candidates := make([]domain.MergeRequestCandidate, len(mergeRequests))
	for index, mergeRequest := range mergeRequests {
		candidates[index].MergeRequest = mergeRequest
		if mergeRequest.HeadSHA != "" {
			// Without a comparison the page only lacks the warning.
			candidates[index].Comparison, _ = service.dependencies.History.Compare(ctx, repo, history.Head, mergeRequest.HeadSHA)
		}
	}
	slices.SortStableFunc(candidates, func(first, second domain.MergeRequestCandidate) int {
		return cmp.Or(
			cmp.Compare(relationRank(first.Comparison.Relation), relationRank(second.Comparison.Relation)),
			cmp.Compare(first.Comparison.Behind, second.Comparison.Behind),
		)
	})
	review := &branchReview{
		dependencies:    service.dependencies,
		service:         service,
		repo:            repo,
		options:         options,
		history:         history,
		candidates:      candidates,
		mergeRequestErr: lookupErr,
		rendered:        map[domain.DiffRange]domain.RenderedDiff{},
	}
	switch {
	case lookupErr != nil:
	case chosen != nil:
		for _, candidate := range candidates {
			if sameMergeRequest(candidate.MergeRequest, *chosen) {
				review.mergeRequest, review.comparison = candidate.MergeRequest, candidate.Comparison
			}
		}
	case len(candidates) == 0:
		review.mergeRequestErr = domain.ErrNoMergeRequest
	default:
		review.mergeRequestErr = domain.ErrMergeRequestNotChosen
	}
	return review, nil
}

// relationRank orders the candidates: at HEAD, then ahead of it, then
// those HEAD has moved past or away from.
func relationRank(relation domain.HeadRelation) int {
	switch relation {
	case domain.HeadPushed:
		return 0
	case domain.HeadBehind:
		return 1
	case domain.HeadAhead:
		return 2
	case domain.HeadDiverged:
		return 3
	case domain.HeadNotFetched:
		return 4
	}
	return 5
}

func sameMergeRequest(first, second domain.MergeRequest) bool {
	return first.Forge == second.Forge && first.APIBase == second.APIBase && first.Project == second.Project && first.Number == second.Number
}

// history compares with the merge request's target unless one is given. A
// target the repo doesn't know, e.g. one never fetched, falls back to the
// usual one rather than failing the review.
func (service *Service) history(ctx context.Context, repo domain.WorkspaceRepo, target string, mergeRequest *domain.MergeRequest) (domain.BranchHistory, error) {
	if target != "" || mergeRequest == nil || mergeRequest.TargetBranch == "" {
		return service.dependencies.History.History(ctx, repo, target)
	}
	history, err := service.dependencies.History.History(ctx, repo, mergeRequest.TargetBranch)
	if err == nil {
		return history, nil
	}
	return service.dependencies.History.History(ctx, repo, "")
}

type branchReview struct {
	dependencies Dependencies
	service      *Service
	repo         domain.WorkspaceRepo
	options      port.ReviewOptions
	history      domain.BranchHistory
	candidates   []domain.MergeRequestCandidate
	// mergeRequest and comparison are the chosen candidate's; without one
	// mergeRequestErr says why.
	mergeRequest    domain.MergeRequest
	mergeRequestErr error
	comparison      domain.HeadComparison

	// draftsMutex serialises the writes of drafts and the submit, so a
	// draft saved while submitting is neither lost nor miscounted.
	draftsMutex sync.Mutex

	// rendered keeps each range rendered once: commits never change.
	renderedMutex sync.Mutex
	rendered      map[domain.DiffRange]domain.RenderedDiff
}

func (review *branchReview) History() domain.BranchHistory {
	return review.history
}

func (review *branchReview) MergeRequest() (domain.MergeRequest, error) {
	return review.mergeRequest, review.mergeRequestErr
}

func (review *branchReview) HeadComparison() domain.HeadComparison {
	return review.comparison
}

func (review *branchReview) MergeRequestCandidates() []domain.MergeRequestCandidate {
	return slices.Clone(review.candidates)
}

func (review *branchReview) ChooseMergeRequest(ctx context.Context, index int) (port.BranchReview, error) {
	if index < 0 || index >= len(review.candidates) {
		return nil, fmt.Errorf("merge request %d of %d: no such candidate", index+1, len(review.candidates))
	}
	mergeRequests := make([]domain.MergeRequest, len(review.candidates))
	for position, candidate := range review.candidates {
		mergeRequests[position] = candidate.MergeRequest
	}
	chosen := mergeRequests[index]
	chosenReview, err := review.service.newReview(ctx, review.repo, review.options, mergeRequests, nil, &chosen)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", review.repo.Name, err)
	}
	return chosenReview, nil
}

func (review *branchReview) Threads(ctx context.Context) ([]domain.Thread, error) {
	if review.mergeRequestErr != nil {
		return nil, review.mergeRequestErr
	}
	return review.dependencies.MergeRequests.Threads(ctx, review.mergeRequest)
}

func (review *branchReview) GeneralComments(ctx context.Context) ([]domain.GeneralComment, error) {
	if review.mergeRequestErr != nil {
		return nil, review.mergeRequestErr
	}
	return review.dependencies.MergeRequests.GeneralComments(ctx, review.mergeRequest)
}

func (review *branchReview) Range(commit string) (domain.DiffRange, error) {
	repoName := review.history.Repo.Name
	if commit == "" {
		return domain.DiffRange{Repo: repoName, From: review.history.Base, To: review.history.Head}, nil
	}
	found, known := review.history.Commit(commit)
	if !known {
		return domain.DiffRange{}, fmt.Errorf("%s: %w", commit, domain.ErrNoSuchCommit)
	}
	return domain.DiffRange{Repo: repoName, From: found.Parent, To: found.SHA}, nil
}

func (review *branchReview) Diff(ctx context.Context, commit string) ([]domain.FileDiff, error) {
	diffRange, err := review.Range(commit)
	if err != nil {
		return nil, err
	}
	return review.dependencies.Snapshots.Diff(ctx, diffRange.Repo, diffRange.From, diffRange.To)
}

func (review *branchReview) RenderDiff(ctx context.Context, commit string) (domain.RenderedDiff, error) {
	diffRange, err := review.Range(commit)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	review.renderedMutex.Lock()
	rendered, known := review.rendered[diffRange]
	review.renderedMutex.Unlock()
	if known {
		return rendered, nil
	}
	rendered, err = review.dependencies.DiffRenderer.RenderRange(ctx, diffRange)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	review.renderedMutex.Lock()
	review.rendered[diffRange] = rendered
	review.renderedMutex.Unlock()
	return rendered, nil
}
