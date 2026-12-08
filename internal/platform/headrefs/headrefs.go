// Package headrefs reads from git, never changing the repo, where a repo's
// HEAD stands on its forge remote: the remote, HEAD's commit and the remote
// branches a merge request for HEAD may come from.
package headrefs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

// ErrNoRemote: the repo lacks the remote HEAD's merge requests are on.
var ErrNoRemote = errors.New("the repo has no such remote")

type Head struct {
	// RemoteName is the remote the checked-out branch tracks, else origin.
	RemoteName string
	RemoteURL  string
	// SHA is HEAD's commit, "" while HEAD is unborn.
	SHA string
	// Branch is the checked-out branch's name on the remote, "" on a
	// detached HEAD.
	Branch string
	// Containing are the remote's branches, as last fetched, whose tip is
	// HEAD or a descendant of it. They are left out when the remote's
	// default branch has HEAD: then every branch made since has it too.
	Containing []string
}

// MergeRequest is what Belongs needs to know of a merge request.
type MergeRequest struct {
	SourceBranch string
	TargetBranch string
	HeadSHA      string
}

// Read reads where the repo at repoPath, with branch checked out ("" on
// a detached HEAD), stands; it fails with ErrNoRemote when the repo lacks
// the remote.
func Read(ctx context.Context, repoPath, branch string) (Head, error) {
	head := Head{RemoteName: "origin", Branch: branch}
	if branch != "" {
		remoteName, err := configValue(ctx, repoPath, "branch."+branch+".remote")
		if err != nil {
			return Head{}, err
		}
		if remoteName != "" && remoteName != "." {
			head.RemoteName = remoteName
			mergeRef, err := configValue(ctx, repoPath, "branch."+branch+".merge")
			if err != nil {
				return Head{}, err
			}
			if trackedBranch, isBranch := strings.CutPrefix(mergeRef, "refs/heads/"); isBranch && trackedBranch != "" {
				head.Branch = trackedBranch
			}
		}
	}
	remoteURL, err := remoteURL(ctx, repoPath, head.RemoteName)
	if err != nil {
		return Head{}, err
	}
	head.RemoteURL = remoteURL
	output, exitCode, err := gitexec.OutputAllowing(ctx, repoPath, []int{1, 128}, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return Head{}, err
	}
	if exitCode != 0 {
		return head, nil
	}
	head.SHA = strings.TrimSpace(output)
	head.Containing, err = head.containing(ctx, repoPath)
	return head, err
}

func (head Head) containing(ctx context.Context, repoPath string) ([]string, error) {
	remotePrefix := "refs/remotes/" + head.RemoteName + "/"
	if defaultRef, err := gitexec.Run(ctx, repoPath, "symbolic-ref", "--quiet", remotePrefix+"HEAD"); err == nil && defaultRef != "" {
		if published, err := gitexec.Succeeds(ctx, repoPath, "merge-base", "--is-ancestor", head.SHA, defaultRef); err == nil && published {
			return nil, nil
		}
	}
	output, err := gitexec.Output(ctx, repoPath, nil, "for-each-ref", "--format=%(refname)", "--contains", head.SHA, remotePrefix)
	if err != nil {
		return nil, err
	}
	var branches []string
	for line := range strings.SplitSeq(output, "\n") {
		branch, onRemote := strings.CutPrefix(strings.TrimSpace(line), remotePrefix)
		if onRemote && branch != "" && branch != "HEAD" {
			branches = append(branches, branch)
		}
	}
	return branches, nil
}

// SourceBranches are the branches whose merge requests are HEAD's: the
// checked-out one first, then those containing HEAD.
func (head Head) SourceBranches() []string {
	var branches []string
	if head.Branch != "" {
		branches = append(branches, head.Branch)
	}
	for _, branch := range head.Containing {
		if !slices.Contains(branches, branch) {
			branches = append(branches, branch)
		}
	}
	return branches
}

// Belongs tells whether a merge request found by one of SourceBranches is
// HEAD's: one from the checked-out branch or at HEAD is; one ahead of HEAD
// is not when its target, as last fetched, already has HEAD, since HEAD
// is then no change it brings.
func (head Head) Belongs(ctx context.Context, repoPath string, mergeRequest MergeRequest) bool {
	if head.SHA == "" || mergeRequest.HeadSHA == head.SHA || (head.Branch != "" && mergeRequest.SourceBranch == head.Branch) {
		return true
	}
	if mergeRequest.TargetBranch == "" {
		return true
	}
	targetRef := "refs/remotes/" + head.RemoteName + "/" + mergeRequest.TargetBranch
	exists, err := gitexec.Succeeds(ctx, repoPath, "rev-parse", "--verify", "--quiet", targetRef+"^{commit}")
	if err != nil || !exists {
		return true
	}
	inTarget, err := gitexec.Succeeds(ctx, repoPath, "merge-base", "--is-ancestor", head.SHA, targetRef)
	return err != nil || !inTarget
}

func configValue(ctx context.Context, repoPath, key string) (string, error) {
	output, _, err := gitexec.OutputAllowing(ctx, repoPath, []int{1}, "config", "--get", key)
	return strings.TrimSpace(output), err
}

// remoteURL fails with ErrNoRemote when the repo has no such remote.
func remoteURL(ctx context.Context, repoPath, remoteName string) (string, error) {
	const noSuchRemote = 2
	output, exitCode, err := gitexec.OutputAllowing(ctx, repoPath, []int{noSuchRemote}, "remote", "get-url", remoteName)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNoRemote, err)
	}
	if exitCode == noSuchRemote {
		return "", fmt.Errorf("%w: %q", ErrNoRemote, remoteName)
	}
	return strings.TrimSpace(output), nil
}
