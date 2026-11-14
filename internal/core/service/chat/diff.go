package chat

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func (session *session) Diff(ctx context.Context, scope port.DiffScope) ([]domain.FileDiff, error) {
	diffRanges, err := session.diffRanges(ctx, scope, "")
	if err != nil {
		return nil, err
	}
	return session.parseRanges(ctx, diffRanges)
}

func (session *session) RenderDiff(ctx context.Context, scope port.DiffScope, target port.DiffTarget) ([]domain.RenderedDiff, error) {
	if target.Path != "" && target.Repo == "" {
		return nil, errors.New("a diff path needs a repo")
	}
	diffRanges, err := session.diffRanges(ctx, scope, target.Repo)
	if err != nil {
		return nil, err
	}
	var rendered []domain.RenderedDiff
	for _, diffRange := range diffRanges {
		diffRange.Path = target.Path
		repoDiff, err := session.dependencies.DiffRenderer.RenderRange(ctx, diffRange)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", diffRange.Repo, err)
		}
		if len(repoDiff.Files) > 0 {
			rendered = append(rendered, repoDiff)
		}
	}
	return rendered, nil
}

func (session *session) HostDiffView(ctx context.Context, scope port.DiffScope, target port.DiffTarget, sideBySide bool) (domain.HostCommand, error) {
	if target.Repo == "" {
		return domain.HostCommand{}, errors.New("the host diff view needs a repo")
	}
	diffRanges, err := session.diffRanges(ctx, scope, target.Repo)
	if err != nil {
		return domain.HostCommand{}, err
	}
	if len(diffRanges) == 0 {
		return domain.HostCommand{}, fmt.Errorf("no snapshots of %s in this scope", target.Repo)
	}
	diffRange := diffRanges[0]
	diffRange.Path = target.Path
	return session.dependencies.DiffRenderer.HostView(ctx, diffRange, sideBySide)
}

func (session *session) RenderChange(ctx context.Context, change domain.FileChange) (domain.RenderedDiff, error) {
	return session.dependencies.DiffRenderer.RenderChange(ctx, change)
}

// diffRanges resolves a scope to one range per repo, all repos when onlyRepo is empty.
func (session *session) diffRanges(ctx context.Context, scope port.DiffScope, onlyRepo string) ([]domain.DiffRange, error) {
	if scope.Turn == 0 {
		return session.branchRanges(ctx, onlyRepo)
	}
	var diffRanges []domain.DiffRange
	if scope.BetweenTurns {
		records := session.BetweenTurns()
		recordIndex := slices.IndexFunc(records, func(record domain.ChangesBetweenTurns) bool { return record.AfterTurn == scope.Turn })
		if recordIndex < 0 {
			return nil, fmt.Errorf("changes after turn %d: %w", scope.Turn, domain.ErrNoSuchTurn)
		}
		diffRanges = rangesBetween(records[recordIndex].From, records[recordIndex].To)
	} else {
		turns := session.Turns()
		turnIndex := slices.IndexFunc(turns, func(turn domain.Turn) bool { return turn.Index == scope.Turn })
		if turnIndex < 0 {
			return nil, fmt.Errorf("turn %d: %w", scope.Turn, domain.ErrNoSuchTurn)
		}
		diffRanges = turnRanges(turns[turnIndex])
	}
	if onlyRepo != "" {
		diffRanges = slices.DeleteFunc(diffRanges, func(diffRange domain.DiffRange) bool { return diffRange.Repo != onlyRepo })
	}
	return diffRanges, nil
}

// turnRanges covers the repos snapshotted both before and after the turn.
func turnRanges(turn domain.Turn) []domain.DiffRange {
	return rangesBetween(turn.Before, turn.After)
}

// rangesBetween covers the repos snapshotted in both sets.
func rangesBetween(from, to domain.SnapshotSet) []domain.DiffRange {
	var diffRanges []domain.DiffRange
	for _, repo := range slices.Sorted(maps.Keys(to)) {
		fromCommit, recorded := from[repo]
		if !recorded {
			continue
		}
		diffRanges = append(diffRanges, domain.DiffRange{Repo: repo, From: fromCommit, To: to[repo]})
	}
	return diffRanges
}

// branchRanges runs from each branch's merge base with its repo's default
// branch to a snapshot taken now.
func (session *session) branchRanges(ctx context.Context, onlyRepo string) ([]domain.DiffRange, error) {
	var diffRanges []domain.DiffRange
	for _, repo := range session.workspace.Repos {
		if onlyRepo != "" && repo.Name != onlyRepo {
			continue
		}
		base, err := session.dependencies.Workspace.MergeBase(ctx, repo)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", repo.Name, err)
		}
		now, err := session.dependencies.Snapshots.Take(ctx, repo)
		if err != nil {
			return nil, err
		}
		diffRanges = append(diffRanges, domain.DiffRange{Repo: repo.Name, From: base, To: now})
	}
	return diffRanges, nil
}

func (session *session) parseRanges(ctx context.Context, diffRanges []domain.DiffRange) ([]domain.FileDiff, error) {
	var files []domain.FileDiff
	for _, diffRange := range diffRanges {
		repoFiles, err := session.dependencies.Snapshots.Diff(ctx, diffRange.Repo, diffRange.From, diffRange.To)
		if err != nil {
			return nil, err
		}
		files = append(files, repoFiles...)
	}
	return files, nil
}

func (session *session) turnDiff(ctx context.Context, turn domain.Turn) ([]domain.FileDiff, error) {
	return session.parseRanges(ctx, turnRanges(turn))
}
