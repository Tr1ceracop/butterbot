package domain

import "errors"

var ErrNoDefaultBranch = errors.New("no default branch: neither origin/HEAD nor main or master")

// Workspace is the directory butterbot watches, and the git repos it holds.
type Workspace struct {
	Root  string
	Repos []WorkspaceRepo
	// AgentDir is where the agent runs: Root, or a directory inside it.
	AgentDir string
}

// WorkspaceRepo is a repo's worktree inside the workspace. Name is the
// worktree's directory name, unique within the workspace.
type WorkspaceRepo struct {
	Name string
	Path string
	// Branch is checked out at Path; empty when HEAD is detached.
	Branch string
}
