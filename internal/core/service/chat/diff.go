package chat

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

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
		repoDiff, err := session.renderRange(ctx, diffRange)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", diffRange.Repo, err)
		}
		if len(repoDiff.Files) > 0 {
			rendered = append(rendered, repoDiff)
		}
	}
	return rendered, nil
}

// renderedLimit bounds the rendered ranges kept; a live diff is asked for
// again and again, mostly unchanged.
const renderedLimit = 32

// renderRange renders a range once: snapshot commits never change.
func (session *session) renderRange(ctx context.Context, diffRange domain.DiffRange) (domain.RenderedDiff, error) {
	session.renderedMutex.Lock()
	rendered, known := session.rendered[diffRange]
	session.renderedMutex.Unlock()
	if known {
		return rendered, nil
	}
	rendered, err := session.dependencies.DiffRenderer.RenderRange(ctx, diffRange)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	session.renderedMutex.Lock()
	if len(session.rendered) >= renderedLimit {
		clear(session.rendered)
	}
	session.rendered[diffRange] = rendered
	session.renderedMutex.Unlock()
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

func (session *session) FilePath(scope port.DiffScope, target port.DiffTarget) (string, error) {
	if target.Repo == "" || target.Path == "" {
		return "", errors.New("a file path needs a repo and a path")
	}
	if scope.Kind == port.ScopeWorktree {
		session.mutex.Lock()
		worktree, known := session.worktrees.Of(scope.Agent)
		session.mutex.Unlock()
		if !known {
			return "", fmt.Errorf("subagent %s: %w", scope.Agent, domain.ErrNoWorktree)
		}
		return filepath.Join(worktree.Path, filepath.FromSlash(target.Path)), nil
	}
	for _, repo := range session.workspace.Repos {
		if repo.Name == target.Repo {
			return filepath.Join(repo.Path, filepath.FromSlash(target.Path)), nil
		}
	}
	return "", fmt.Errorf("no repo %s in the workspace", target.Repo)
}

func (session *session) RenderChange(ctx context.Context, change domain.FileChange) (domain.RenderedDiff, error) {
	return session.dependencies.DiffRenderer.RenderChange(ctx, change)
}

// diffRanges resolves a scope to one range per repo, all repos when onlyRepo is empty.
func (session *session) diffRanges(ctx context.Context, scope port.DiffScope, onlyRepo string) ([]domain.DiffRange, error) {
	var diffRanges []domain.DiffRange
	var err error
	switch scope.Kind {
	case port.ScopeBranch:
		return session.branchRanges(ctx, onlyRepo)
	case port.ScopeTurn:
		diffRanges, err = session.turnRanges(ctx, scope.Turn, onlyRepo)
	case port.ScopeToolCall:
		diffRanges, err = session.callRanges(ctx, scope.ToolUseID, onlyRepo)
	case port.ScopeAgent:
		diffRanges, err = session.agentRanges(ctx, scope.Agent, onlyRepo)
	case port.ScopeWorktree:
		diffRanges, err = session.worktreeRanges(ctx, scope.Agent)
	default:
		return nil, fmt.Errorf("unknown diff scope %d", scope.Kind)
	}
	if err != nil {
		return nil, err
	}
	return onlyIn(diffRanges, onlyRepo), nil
}

func onlyIn(diffRanges []domain.DiffRange, onlyRepo string) []domain.DiffRange {
	if onlyRepo == "" {
		return diffRanges
	}
	return slices.DeleteFunc(diffRanges, func(diffRange domain.DiffRange) bool { return diffRange.Repo != onlyRepo })
}

// turnRanges run from the turn's start to the next turn's start, or to now
// when no turn followed.
func (session *session) turnRanges(ctx context.Context, turnIndex int, onlyRepo string) ([]domain.DiffRange, error) {
	session.mutex.Lock()
	starts := make([]domain.Turn, 0, len(session.turns)+1)
	starts = append(starts, session.turns...)
	if session.runningTurn.Index > 0 {
		starts = append(starts, session.runningTurn)
	}
	session.mutex.Unlock()
	position := slices.IndexFunc(starts, func(turn domain.Turn) bool { return turn.Index == turnIndex })
	if position < 0 {
		return nil, fmt.Errorf("turn %d: %w", turnIndex, domain.ErrNoSuchTurn)
	}
	if position+1 < len(starts) {
		return domain.RangesBetween(starts[position].Before, starts[position+1].Before), nil
	}
	now, err := session.peek(ctx, onlyRepo)
	if err != nil {
		return nil, err
	}
	return domain.RangesBetween(starts[position].Before, now), nil
}

func (session *session) callRanges(ctx context.Context, toolUseID, onlyRepo string) ([]domain.DiffRange, error) {
	session.mutex.Lock()
	call, known := session.toolSnapshots.Call(toolUseID)
	session.mutex.Unlock()
	if !known {
		return nil, fmt.Errorf("%s: %w", toolUseID, domain.ErrNoSuchToolCall)
	}
	after := call.After
	if !call.Finished() {
		now, err := session.peek(ctx, onlyRepo)
		if err != nil {
			return nil, err
		}
		after = now
	}
	return domain.RangesBetween(call.Before, after), nil
}

// agentRanges combine the agent's steps per repo, onto the snapshot
// before its first step there.
func (session *session) agentRanges(ctx context.Context, agent, onlyRepo string) ([]domain.DiffRange, error) {
	session.mutex.Lock()
	steps := session.toolSnapshots.AgentSteps(agent)
	session.mutex.Unlock()
	stepsByRepo := map[string][]domain.DiffRange{}
	for _, step := range steps {
		for _, diffRange := range domain.RangesBetween(step.Before, step.After) {
			if diffRange.From != diffRange.To && (onlyRepo == "" || diffRange.Repo == onlyRepo) {
				stepsByRepo[diffRange.Repo] = append(stepsByRepo[diffRange.Repo], diffRange)
			}
		}
	}
	if len(stepsByRepo) == 0 {
		return nil, domain.ErrNoAgentChanges
	}
	var diffRanges []domain.DiffRange
	for _, repo := range slices.Sorted(maps.Keys(stepsByRepo)) {
		repoSteps := stepsByRepo[repo]
		base := repoSteps[0].From
		combined, err := session.dependencies.Snapshots.Combine(ctx, repo, base, repoSteps)
		if err != nil {
			return nil, err
		}
		diffRanges = append(diffRanges, domain.DiffRange{Repo: repo, From: base, To: combined})
	}
	return diffRanges, nil
}

// worktreeRanges run from where the subagent's worktree left its repo to
// the worktree now: what merging it would bring, its commits included.
func (session *session) worktreeRanges(ctx context.Context, agent string) ([]domain.DiffRange, error) {
	session.mutex.Lock()
	worktree, known := session.worktrees.Of(agent)
	session.mutex.Unlock()
	if !known {
		return nil, fmt.Errorf("subagent %s: %w", agent, domain.ErrNoWorktree)
	}
	repo, found := session.repoHolding(worktree.Path)
	if !found {
		return nil, fmt.Errorf("%s is in none of the workspace's repos: %w", worktree.Path, domain.ErrNoWorktree)
	}
	checkout := domain.WorkspaceRepo{Name: repo.Name, Path: worktree.Path, Branch: worktree.Branch}
	base, err := session.dependencies.Workspace.WorktreeBase(ctx, repo, checkout)
	if err != nil {
		return nil, err
	}
	now, err := session.dependencies.Snapshots.Peek(ctx, checkout)
	if err != nil {
		return nil, err
	}
	return []domain.DiffRange{{Repo: repo.Name, From: base, To: now}}, nil
}

// repoHolding is the workspace repo whose directory holds path.
func (session *session) repoHolding(path string) (domain.WorkspaceRepo, bool) {
	for _, repo := range session.workspace.Repos {
		relative, err := filepath.Rel(repo.Path, path)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return repo, true
		}
	}
	return domain.WorkspaceRepo{}, false
}

// peek looks at the worktrees now without keeping the snapshots.
func (session *session) peek(ctx context.Context, onlyRepo string) (domain.SnapshotSet, error) {
	snapshots := domain.SnapshotSet{}
	for _, repo := range session.workspace.Repos {
		if onlyRepo != "" && repo.Name != onlyRepo {
			continue
		}
		commit, err := session.dependencies.Snapshots.Peek(ctx, repo)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", repo.Name, err)
		}
		snapshots[repo.Name] = commit
	}
	return snapshots, nil
}

// branchRanges run from each branch's merge base with its repo's default
// branch to now.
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
		now, err := session.dependencies.Snapshots.Peek(ctx, repo)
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
