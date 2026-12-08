package review

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type fakeWorkspace struct{ port.WorkspaceSource }

func (fakeWorkspace) Workspace(context.Context) (domain.Workspace, error) {
	return domain.Workspace{Root: "/work", Repos: []domain.WorkspaceRepo{{Name: "api", Path: "/work/api", Branch: "feat"}}}, nil
}

type fakeHistory struct {
	targets []string
	// unknown are targets the repo has no ref for.
	unknown map[string]bool
}

func (history *fakeHistory) History(_ context.Context, repo domain.WorkspaceRepo, target string) (domain.BranchHistory, error) {
	history.targets = append(history.targets, target)
	if history.unknown[target] {
		return domain.BranchHistory{}, domain.ErrNoDefaultBranch
	}
	return domain.BranchHistory{Repo: repo, Target: "origin/main", Base: "base", Head: "c2", Commits: []domain.Commit{
		{SHA: "c1", Parent: "base", Subject: "first"},
		{SHA: "c2", Parent: "c1", Subject: "second"},
	}}, nil
}

// Compare takes a remote "ahead-<n>" as n commits ahead of local.
func (history *fakeHistory) Compare(_ context.Context, _ domain.WorkspaceRepo, local, remote string) (domain.HeadComparison, error) {
	if local == remote {
		return domain.HeadComparison{Relation: domain.HeadPushed}, nil
	}
	var behind int
	if _, err := fmt.Sscanf(remote, "ahead-%d", &behind); err == nil {
		return domain.HeadComparison{Relation: domain.HeadBehind, Behind: behind}, nil
	}
	return domain.HeadComparison{Relation: domain.HeadAhead, Unpushed: []string{local}}, nil
}

type fakeSnapshots struct {
	port.SnapshotStore
	peeked []string
	diffed []domain.DiffRange
}

func (snapshots *fakeSnapshots) Peek(_ context.Context, repo domain.WorkspaceRepo) (string, error) {
	snapshots.peeked = append(snapshots.peeked, repo.Name)
	return "peek", nil
}

func (snapshots *fakeSnapshots) Diff(_ context.Context, repo, from, to string) ([]domain.FileDiff, error) {
	snapshots.diffed = append(snapshots.diffed, domain.DiffRange{Repo: repo, From: from, To: to})
	return nil, nil
}

type fakeRenderer struct {
	port.DiffRenderer
	ranges []domain.DiffRange
}

func (renderer *fakeRenderer) RenderRange(_ context.Context, diffRange domain.DiffRange) (domain.RenderedDiff, error) {
	renderer.ranges = append(renderer.ranges, diffRange)
	return domain.RenderedDiff{Snapshot: diffRange.To}, nil
}

func TestReviewDiffsAllChangesAndEachCommit(t *testing.T) {
	ctx := context.Background()
	history, snapshots, renderer := &fakeHistory{}, &fakeSnapshots{}, &fakeRenderer{}
	service := New(Dependencies{Workspace: fakeWorkspace{}, History: history, Snapshots: snapshots, DiffRenderer: renderer})

	review, err := service.Open(ctx, "api", port.ReviewOptions{Target: "release"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(history.targets, []string{"release"}) || !reflect.DeepEqual(snapshots.peeked, []string{"api"}) {
		t.Errorf("targets %v, peeked %v", history.targets, snapshots.peeked)
	}
	for _, commit := range []string{"", "c2", ""} {
		if _, err := review.RenderDiff(ctx, commit); err != nil {
			t.Fatal(err)
		}
	}
	want := []domain.DiffRange{{Repo: "api", From: "base", To: "c2"}, {Repo: "api", From: "c1", To: "c2"}}
	if !reflect.DeepEqual(renderer.ranges, want) {
		t.Errorf("rendered %+v, want %+v rendered once each", renderer.ranges, want)
	}
	if _, err := review.Diff(ctx, "c1"); err != nil || !reflect.DeepEqual(snapshots.diffed, []domain.DiffRange{{Repo: "api", From: "base", To: "c1"}}) {
		t.Errorf("diffed %+v, %v", snapshots.diffed, err)
	}
	if _, err := review.Range("elsewhere"); !errors.Is(err, domain.ErrNoSuchCommit) {
		t.Errorf("unknown commit: %v", err)
	}
	if _, err := service.Open(ctx, "web", port.ReviewOptions{}); !errors.Is(err, domain.ErrNoSuchRepo) {
		t.Errorf("unknown repo: %v", err)
	}
}

type fakeMergeRequests struct {
	found     []domain.MergeRequest
	findErr   error
	threads   []domain.Thread
	threadsOf []int
	general   []domain.GeneralComment
	generalOf []int
}

func (source *fakeMergeRequests) FindForHead(context.Context, domain.WorkspaceRepo) ([]domain.MergeRequest, error) {
	return source.found, source.findErr
}

func (source *fakeMergeRequests) Threads(_ context.Context, mergeRequest domain.MergeRequest) ([]domain.Thread, error) {
	source.threadsOf = append(source.threadsOf, mergeRequest.Number)
	return source.threads, nil
}

func (source *fakeMergeRequests) GeneralComments(_ context.Context, mergeRequest domain.MergeRequest) ([]domain.GeneralComment, error) {
	source.generalOf = append(source.generalOf, mergeRequest.Number)
	return source.general, nil
}

func TestReviewComparesWithTheMergeRequestsTarget(t *testing.T) {
	ctx := context.Background()
	mergeRequests := &fakeMergeRequests{
		found:   []domain.MergeRequest{{Number: 7, TargetBranch: "develop"}},
		threads: []domain.Thread{{ID: "t1", Path: "a.go", Line: 3}},
		general: []domain.GeneralComment{{ID: "g1", Comments: []domain.ThreadComment{{Author: "bob", Body: "lgtm"}}}},
	}
	history := &fakeHistory{}
	service := New(Dependencies{Workspace: fakeWorkspace{}, History: history, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{}, MergeRequests: mergeRequests})

	review, err := service.Open(ctx, "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if mergeRequest, err := review.MergeRequest(); err != nil || mergeRequest.Number != 7 {
		t.Errorf("MergeRequest() = %+v, %v", mergeRequest, err)
	}
	threads, err := review.Threads(ctx)
	if err != nil || len(threads) != 1 || !reflect.DeepEqual(mergeRequests.threadsOf, []int{7}) {
		t.Errorf("Threads() = %+v, %v; asked for %v", threads, err, mergeRequests.threadsOf)
	}
	general, err := review.GeneralComments(ctx)
	if err != nil || !reflect.DeepEqual(general, mergeRequests.general) || !reflect.DeepEqual(mergeRequests.generalOf, []int{7}) {
		t.Errorf("GeneralComments() = %+v, %v; asked for %v", general, err, mergeRequests.generalOf)
	}
	if _, err := service.Open(ctx, "api", port.ReviewOptions{Target: "release"}); err != nil {
		t.Fatal(err)
	}
	history.unknown = map[string]bool{"develop": true}
	if _, err := service.Open(ctx, "api", port.ReviewOptions{}); err != nil {
		t.Fatalf("unfetched target: %v", err)
	}
	if want := []string{"develop", "release", "develop", ""}; !reflect.DeepEqual(history.targets, want) {
		t.Errorf("targets %q, want %q", history.targets, want)
	}
}

func TestForgeFailuresLeaveTheReviewWithoutMergeRequest(t *testing.T) {
	ctx := context.Background()
	for _, findErr := range []error{domain.ErrUnknownForge, domain.ErrForgeAuth, domain.ErrNoMergeRequest, errors.New("connection refused")} {
		history := &fakeHistory{}
		mergeRequests := &fakeMergeRequests{findErr: findErr}
		if errors.Is(findErr, domain.ErrNoMergeRequest) {
			mergeRequests.findErr = nil
		}
		service := New(Dependencies{Workspace: fakeWorkspace{}, History: history, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{}, MergeRequests: mergeRequests})
		review, err := service.Open(ctx, "api", port.ReviewOptions{})
		if err != nil {
			t.Fatalf("%v: Open() = %v", findErr, err)
		}
		if _, err := review.MergeRequest(); !errors.Is(err, findErr) {
			t.Errorf("MergeRequest() err = %v, want %v", err, findErr)
		}
		if _, err := review.Threads(ctx); !errors.Is(err, findErr) || len(mergeRequests.threadsOf) != 0 {
			t.Errorf("Threads() err = %v, asked the forge %v", err, mergeRequests.threadsOf)
		}
		if _, err := review.GeneralComments(ctx); !errors.Is(err, findErr) || len(mergeRequests.generalOf) != 0 {
			t.Errorf("GeneralComments() err = %v, asked the forge %v", err, mergeRequests.generalOf)
		}
		if !reflect.DeepEqual(history.targets, []string{""}) {
			t.Errorf("targets %q", history.targets)
		}
	}
	review, err := New(Dependencies{Workspace: fakeWorkspace{}, History: &fakeHistory{}, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{}}).Open(ctx, "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.MergeRequest(); !errors.Is(err, domain.ErrUnknownForge) {
		t.Errorf("without a source: %v", err)
	}
}

func TestSeveralMergeRequestsWaitForAChoice(t *testing.T) {
	ctx := context.Background()
	mergeRequests := &fakeMergeRequests{found: []domain.MergeRequest{
		{Number: 3, TargetBranch: "release", HeadSHA: "elsewhere"},
		{Number: 5, TargetBranch: "main", HeadSHA: "ahead-4"},
		{Number: 7, TargetBranch: "develop", HeadSHA: "c2"},
		{Number: 9, TargetBranch: "main", HeadSHA: "ahead-1"},
	}}
	history := &fakeHistory{}
	service := New(Dependencies{Workspace: fakeWorkspace{}, History: history, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{}, MergeRequests: mergeRequests})

	review, err := service.Open(ctx, "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.MergeRequest(); !errors.Is(err, domain.ErrMergeRequestNotChosen) {
		t.Errorf("MergeRequest() err = %v, want ErrMergeRequestNotChosen", err)
	}
	if _, err := review.Threads(ctx); !errors.Is(err, domain.ErrMergeRequestNotChosen) || len(mergeRequests.threadsOf) != 0 {
		t.Errorf("Threads() err = %v, asked the forge %v", err, mergeRequests.threadsOf)
	}
	var order []int
	for _, candidate := range review.MergeRequestCandidates() {
		order = append(order, candidate.MergeRequest.Number)
	}
	if want := []int{7, 9, 5, 3}; !reflect.DeepEqual(order, want) {
		t.Errorf("candidates %v, want at HEAD, then fewest commits ahead first", order)
	}

	chosen, err := review.ChooseMergeRequest(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	mergeRequest, err := chosen.MergeRequest()
	if err != nil || mergeRequest.Number != 5 {
		t.Errorf("chosen MergeRequest() = %+v, %v", mergeRequest, err)
	}
	if comparison := chosen.HeadComparison(); comparison.Relation != domain.HeadBehind || comparison.Behind != 4 {
		t.Errorf("chosen comparison %+v", comparison)
	}
	if _, err := review.MergeRequest(); !errors.Is(err, domain.ErrMergeRequestNotChosen) {
		t.Errorf("choosing changed the review it was called on: %v", err)
	}
	if want := []string{"", "main"}; !reflect.DeepEqual(history.targets, want) {
		t.Errorf("targets %q, want %q", history.targets, want)
	}
	if _, err := review.ChooseMergeRequest(ctx, 4); err == nil {
		t.Error("ChooseMergeRequest(4) of 4 succeeded")
	}
}

func TestNoMergeRequestFoundForHead(t *testing.T) {
	service := New(Dependencies{Workspace: fakeWorkspace{}, History: &fakeHistory{}, Snapshots: &fakeSnapshots{}, DiffRenderer: &fakeRenderer{}, MergeRequests: &fakeMergeRequests{}})
	review, err := service.Open(context.Background(), "api", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.MergeRequest(); !errors.Is(err, domain.ErrNoMergeRequest) {
		t.Errorf("MergeRequest() err = %v", err)
	}
	if candidates := review.MergeRequestCandidates(); len(candidates) != 0 {
		t.Errorf("candidates %+v", candidates)
	}
}
