// Package fsstate keeps butterbot's state on disk: where the state directory
// is, and the session logs and review drafts in it.
package fsstate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

const DirName = ".butterbot"

type LayoutOptions struct {
	WorkingDir string
	// Home bounds the search for an existing state directory.
	Home string
	// Dir, when set, is the workspace root.
	Dir string
	// StateDir, when set, holds the state instead of <root>/.butterbot.
	StateDir string
}

// Layout is where the workspace and its state are, and where the agent runs.
type Layout struct {
	Root     string
	StateDir string
	// AgentDir is inside Root, or Root itself.
	AgentDir string
}

func (layout Layout) SnapshotsDir() string { return filepath.Join(layout.StateDir, "snapshots") }

// DraftsDir holds the review drafts kept on this machine, per workspace
// like the sessions.
func (layout Layout) DraftsDir() string {
	return filepath.Join(layout.StateDir, "drafts", layout.WorkspaceKey())
}

// SessionsDir is per workspace, so resuming the newest session never picks
// up another workspace's session from a shared state directory.
func (layout Layout) SessionsDir() string {
	return filepath.Join(layout.StateDir, "sessions", layout.WorkspaceKey())
}

// WorkspaceKey names the workspace in a state directory that several
// workspaces may share, e.g. ones whose repos have the same names.
func (layout Layout) WorkspaceKey() string {
	sum := sha256.Sum256([]byte(layout.Root))
	return hex.EncodeToString(sum[:6])
}

// Locate finds the workspace root: Dir if set, else the nearest directory
// from WorkingDir up holding a .butterbot/, else the git top level of
// WorkingDir, else WorkingDir. The search checks Home only when it starts
// there, and stops at Home.
//
// The agent runs in the git top level of WorkingDir when that is inside the
// root, else in WorkingDir; with Dir set, in the root.
func Locate(ctx context.Context, options LayoutOptions) (Layout, error) {
	root, err := locateRoot(ctx, options)
	if err != nil {
		return Layout{}, err
	}
	layout := Layout{Root: root, StateDir: filepath.Join(root, DirName), AgentDir: root}
	if options.Dir == "" {
		if layout.AgentDir, err = locateAgentDir(ctx, options.WorkingDir, root); err != nil {
			return Layout{}, err
		}
	}
	if options.StateDir != "" {
		if layout.StateDir, err = resolveDir(options.StateDir, false); err != nil {
			return Layout{}, err
		}
	}
	return layout, nil
}

func locateRoot(ctx context.Context, options LayoutOptions) (string, error) {
	if options.Dir != "" {
		return resolveDir(options.Dir, true)
	}
	workingDir, err := resolveDir(options.WorkingDir, true)
	if err != nil {
		return "", err
	}
	if found, ok := searchUp(workingDir, cleanHome(options.Home)); ok {
		return found, nil
	}
	if topLevel, err := gitexec.Run(ctx, workingDir, "rev-parse", "--show-toplevel"); err == nil && topLevel != "" {
		return resolveDir(topLevel, true)
	}
	return workingDir, nil
}

func locateAgentDir(ctx context.Context, workingDir, root string) (string, error) {
	workingDir, err := resolveDir(workingDir, true)
	if err != nil {
		return "", err
	}
	if !isInside(workingDir, root) {
		return root, nil
	}
	topLevel, err := gitexec.Run(ctx, workingDir, "rev-parse", "--show-toplevel")
	if err != nil || topLevel == "" {
		return workingDir, nil
	}
	if topLevel, err = resolveDir(topLevel, true); err != nil || !isInside(topLevel, root) {
		return workingDir, nil
	}
	return topLevel, nil
}

func isInside(dir, root string) bool {
	relative, err := filepath.Rel(root, dir)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func searchUp(start, home string) (string, bool) {
	for dir := start; ; dir = filepath.Dir(dir) {
		if dir == home && dir != start {
			return "", false
		}
		if info, err := os.Stat(filepath.Join(dir, DirName)); err == nil && info.IsDir() {
			return dir, true
		}
		if dir == home || dir == filepath.Dir(dir) {
			return "", false
		}
	}
}

func cleanHome(home string) string {
	if home == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		return resolved
	}
	return filepath.Clean(home)
}

// resolveDir makes dir absolute and resolves symlinks, so the agent's
// session key does not depend on the path it was reached by.
func resolveDir(dir string, mustExist bool) (string, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if errors.Is(err, os.ErrNotExist) && !mustExist {
		return absolute, nil
	}
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(resolved); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", errors.New(dir + " is not a directory")
	}
	return resolved, nil
}

// Ensure creates the state directory with a .gitignore of "*", which keeps
// it out of git status and out of the snapshots.
func (layout Layout) Ensure() error {
	if err := os.MkdirAll(layout.StateDir, 0o755); err != nil {
		return err
	}
	gitignore := filepath.Join(layout.StateDir, ".gitignore")
	if _, err := os.Stat(gitignore); err == nil {
		return nil
	}
	return os.WriteFile(gitignore, []byte("*\n"), 0o644)
}
