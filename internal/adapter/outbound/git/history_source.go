package git

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

type HistorySource struct{}

var _ port.BranchHistorySource = HistorySource{}

func (HistorySource) History(ctx context.Context, repo domain.WorkspaceRepo, target string) (domain.BranchHistory, error) {
	born, err := gitexec.Succeeds(ctx, repo.Path, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return domain.BranchHistory{}, err
	}
	if !born {
		return domain.BranchHistory{}, domain.ErrNoCommits
	}
	head, err := gitexec.Run(ctx, repo.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return domain.BranchHistory{}, err
	}
	targetRef, err := resolveTarget(ctx, repo, target)
	if err != nil {
		return domain.BranchHistory{}, err
	}
	emptyTree, err := gitexec.Run(ctx, repo.Path, "hash-object", "-t", "tree", os.DevNull)
	if err != nil {
		return domain.BranchHistory{}, err
	}
	output, exitCode, err := gitexec.OutputAllowing(ctx, repo.Path, []int{1}, "merge-base", targetRef, head)
	if err != nil {
		return domain.BranchHistory{}, err
	}
	mergeBase := strings.TrimSpace(output)
	revisions := mergeBase + ".." + head
	if exitCode == 1 {
		mergeBase, revisions = emptyTree, head
	}
	commits, err := commitsOf(ctx, repo.Path, revisions, emptyTree)
	if err != nil {
		return domain.BranchHistory{}, err
	}
	return domain.BranchHistory{Repo: repo, Target: targetRef, Base: mergeBase, Head: head, Commits: commits}, nil
}

// resolveTarget names the target as git takes it, e.g. origin/main.
func resolveTarget(ctx context.Context, repo domain.WorkspaceRepo, target string) (string, error) {
	if target != "" {
		remote := upstreamRemote(ctx, repo)
		for _, candidate := range []string{"refs/remotes/" + remote + "/" + target, "refs/heads/" + target, target} {
			exists, err := gitexec.Succeeds(ctx, repo.Path, "rev-parse", "--verify", "--quiet", candidate+"^{commit}")
			if err != nil {
				return "", err
			}
			if exists {
				return shortRef(candidate), nil
			}
		}
		return "", fmt.Errorf("target %s: no such branch or ref", target)
	}
	if upstream := otherUpstream(ctx, repo); upstream != "" {
		return upstream, nil
	}
	return defaultBranch(ctx, repo.Path)
}

func upstreamRemote(ctx context.Context, repo domain.WorkspaceRepo) string {
	if repo.Branch != "" {
		if remote, err := gitexec.Run(ctx, repo.Path, "config", "--get", "branch."+repo.Branch+".remote"); err == nil && remote != "" && remote != "." {
			return remote
		}
	}
	return "origin"
}

// otherUpstream is the branch's upstream when that is another branch, as
// after `git switch -c topic --track origin/main`; an upstream of the same
// name is the branch's own pushed copy, no target.
func otherUpstream(ctx context.Context, repo domain.WorkspaceRepo) string {
	if repo.Branch == "" {
		return ""
	}
	merge, err := gitexec.Run(ctx, repo.Path, "config", "--get", "branch."+repo.Branch+".merge")
	if err != nil || merge == "" || strings.TrimPrefix(merge, "refs/heads/") == repo.Branch {
		return ""
	}
	upstream, err := gitexec.Run(ctx, repo.Path, "rev-parse", "--abbrev-ref", "--symbolic-full-name", repo.Branch+"@{upstream}")
	if err != nil {
		return ""
	}
	return upstream
}

func defaultBranch(ctx context.Context, repoPath string) (string, error) {
	if originHead, err := gitexec.Run(ctx, repoPath, "symbolic-ref", "--short", "--quiet", "refs/remotes/origin/HEAD"); err == nil && originHead != "" {
		return originHead, nil
	}
	for _, candidate := range []string{"main", "master"} {
		exists, err := gitexec.Succeeds(ctx, repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+candidate+"^{commit}")
		if err != nil {
			return "", err
		}
		if exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s: %w", repoPath, domain.ErrNoDefaultBranch)
}

func shortRef(ref string) string {
	if short, isRemote := strings.CutPrefix(ref, "refs/remotes/"); isRemote {
		return short
	}
	return strings.TrimPrefix(ref, "refs/heads/")
}

// commitFormat separates fields by NUL and commits by RS, which neither
// subjects nor names hold.
const commitFormat = "--format=%H%x00%P%x00%an%x00%aI%x00%s%x1e"

func commitsOf(ctx context.Context, repoPath, revisions, emptyTree string) ([]domain.Commit, error) {
	output, err := gitexec.Output(ctx, repoPath, nil, "log", "--reverse", "--no-color", commitFormat, revisions, "--")
	if err != nil {
		return nil, err
	}
	var commits []domain.Commit
	for record := range strings.SplitSeq(output, "\x1e") {
		record = strings.TrimLeft(record, "\n")
		if record == "" {
			continue
		}
		fields := strings.Split(record, "\x00")
		if len(fields) != 5 {
			return nil, fmt.Errorf("git log: unexpected record %q", record)
		}
		parent := emptyTree
		if parents := strings.Fields(fields[1]); len(parents) > 0 {
			parent = parents[0]
		}
		authoredAt, err := time.Parse(time.RFC3339, fields[3])
		if err != nil {
			return nil, fmt.Errorf("git log: date of %s: %w", fields[0], err)
		}
		commits = append(commits, domain.Commit{SHA: fields[0], Parent: parent, Author: fields[2], AuthoredAt: authoredAt, Subject: fields[4]})
	}
	return commits, nil
}

func (HistorySource) Compare(ctx context.Context, repo domain.WorkspaceRepo, local, remote string) (domain.HeadComparison, error) {
	if local == remote {
		return domain.HeadComparison{Relation: domain.HeadPushed}, nil
	}
	// The SHAs come from a forge: an argument starting with "-" would be an option.
	if !isObjectName(local) || !isObjectName(remote) {
		return domain.HeadComparison{}, fmt.Errorf("compare %q with %q: not commit SHAs", local, remote)
	}
	fetched, err := gitexec.Succeeds(ctx, repo.Path, "rev-parse", "--verify", "--quiet", remote+"^{commit}")
	if err != nil {
		return domain.HeadComparison{}, err
	}
	if !fetched {
		return domain.HeadComparison{Relation: domain.HeadNotFetched}, nil
	}
	output, err := gitexec.Output(ctx, repo.Path, nil, "rev-list", remote+".."+local, "--")
	if err != nil {
		return domain.HeadComparison{}, err
	}
	comparison := domain.HeadComparison{Unpushed: strings.Fields(output)}
	missing, err := gitexec.Run(ctx, repo.Path, "rev-list", "--count", local+".."+remote, "--")
	if err != nil {
		return domain.HeadComparison{}, err
	}
	if comparison.Behind, err = strconv.Atoi(missing); err != nil {
		return domain.HeadComparison{}, fmt.Errorf("git rev-list --count: %w", err)
	}
	remoteContained, err := gitexec.Succeeds(ctx, repo.Path, "merge-base", "--is-ancestor", remote, local)
	if err != nil {
		return domain.HeadComparison{}, err
	}
	switch {
	case remoteContained:
		comparison.Relation = domain.HeadAhead
	case len(comparison.Unpushed) == 0:
		comparison.Relation = domain.HeadBehind
	default:
		comparison.Relation = domain.HeadDiverged
	}
	return comparison, nil
}

func isObjectName(sha string) bool {
	if len(sha) < 4 {
		return false
	}
	for _, character := range sha {
		if !strings.ContainsRune("0123456789abcdef", character) {
			return false
		}
	}
	return true
}
