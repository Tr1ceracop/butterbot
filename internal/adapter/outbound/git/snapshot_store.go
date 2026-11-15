package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

// SnapshotStore keeps one bare repo per workspace repo name, out of the
// worktree. It borrows the repo's own objects through alternates and writes
// only what the snapshots add.
type SnapshotStore struct {
	snapshotDir  string
	workspaceKey string

	lastSnapshotsMutex sync.Mutex
	lastSnapshots      map[string]lastSnapshot
}

// lastSnapshot lets Take reuse a commit for an unchanged repo: commits of
// the same tree and parent differ only by their timestamps.
type lastSnapshot struct {
	commit string
	tree   string
	parent string
	kept   bool
}

var _ port.SnapshotStore = (*SnapshotStore)(nil)

// NewSnapshotStore keeps refs and the cached index under workspaceKey, so
// workspaces sharing snapshotDir do not mix them.
func NewSnapshotStore(snapshotDir, workspaceKey string) *SnapshotStore {
	return &SnapshotStore{snapshotDir: snapshotDir, workspaceKey: workspaceKey}
}

const snapshotIdentity = "butterbot"

// Take stages the worktree through an index of the store's own: the agent
// controls the worktree's index and could make a change look unchanged. That
// index persists per workspace, so only files whose stat data changed are hashed.
func (store *SnapshotStore) Take(ctx context.Context, repo domain.WorkspaceRepo) (string, error) {
	return store.record(ctx, repo, true)
}

func (store *SnapshotStore) Peek(ctx context.Context, repo domain.WorkspaceRepo) (string, error) {
	return store.record(ctx, repo, false)
}

func (store *SnapshotStore) Keep(ctx context.Context, repo, commit string) error {
	_, err := gitexec.Run(ctx, store.snapshotRepo(repo), "update-ref", store.snapshotRef(commit), commit)
	return err
}

func (store *SnapshotStore) snapshotRef(commit string) string {
	return "refs/butterbot/" + store.workspaceKey + "/" + commit
}

func (store *SnapshotStore) record(ctx context.Context, repo domain.WorkspaceRepo, keep bool) (string, error) {
	worktreePath := repo.Path
	snapshotRepo, err := store.ensureRepo(ctx, repo)
	if err != nil {
		return "", err
	}
	cachedIndex := filepath.Join(snapshotRepo, "butterbot-index", store.workspaceKey+"-"+pathKey(worktreePath))
	if err := os.MkdirAll(filepath.Dir(cachedIndex), 0o755); err != nil {
		return "", err
	}
	nested, err := nestedWorktrees(ctx, worktreePath)
	if err != nil {
		return "", err
	}
	tree, workIndex, err := store.writeTree(ctx, snapshotRepo, worktreePath, cachedIndex, nested, true)
	if err != nil {
		tree, workIndex, err = store.writeTree(ctx, snapshotRepo, worktreePath, cachedIndex, nested, false)
	}
	if err != nil {
		return "", err
	}
	// Concurrent snapshots of one workspace each leave a valid index; the last one wins.
	if err := os.Rename(workIndex, cachedIndex); err != nil {
		_ = os.Remove(workIndex)
		return "", err
	}

	commitArgs := []string{"commit-tree", tree, "-m", "butterbot snapshot"}
	head, err := gitexec.Run(ctx, worktreePath, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		head = ""
	}
	if head != "" {
		commitArgs = append(commitArgs, "-p", head)
	}
	snapshotKey := repo.Name + "\x00" + repo.Path
	snapshot, found := store.lastSnapshot(snapshotKey)
	if !found || snapshot.tree != tree || snapshot.parent != head {
		commit, err := gitexec.Output(ctx, snapshotRepo, identityEnv(), commitArgs...)
		if err != nil {
			return "", err
		}
		snapshot = lastSnapshot{commit: trimLine(commit), tree: tree, parent: head}
	}
	if keep && !snapshot.kept {
		if err := store.Keep(ctx, repo.Name, snapshot.commit); err != nil {
			return "", err
		}
		snapshot.kept = true
	}
	store.rememberSnapshot(snapshotKey, snapshot)
	return snapshot.commit, nil
}

func (store *SnapshotStore) lastSnapshot(snapshotKey string) (lastSnapshot, bool) {
	store.lastSnapshotsMutex.Lock()
	defer store.lastSnapshotsMutex.Unlock()
	snapshot, found := store.lastSnapshots[snapshotKey]
	return snapshot, found
}

func (store *SnapshotStore) rememberSnapshot(snapshotKey string, snapshot lastSnapshot) {
	store.lastSnapshotsMutex.Lock()
	defer store.lastSnapshotsMutex.Unlock()
	if store.lastSnapshots == nil {
		store.lastSnapshots = map[string]lastSnapshot{}
	}
	store.lastSnapshots[snapshotKey] = snapshot
}

// writeTree stages the worktree into a copy of the cached index, or into an
// empty one when reuse is off, and returns the tree and that index file.
// It leaves out the nested worktrees, also where a cached index still holds
// one as an embedded repo.
func (store *SnapshotStore) writeTree(ctx context.Context, snapshotRepo, worktreePath, cachedIndex string, nested []string, reuse bool) (string, string, error) {
	workIndex, err := os.CreateTemp(filepath.Dir(cachedIndex), "index-*")
	if err != nil {
		return "", "", err
	}
	workIndexPath := workIndex.Name()
	if reuse {
		err = copyFile(cachedIndex, workIndex)
	}
	if closeErr := workIndex.Close(); err == nil {
		err = closeErr
	}
	if err == nil && !reuse {
		// git refuses an empty file as an index; a missing one is a fresh start.
		err = os.Remove(workIndexPath)
	}
	if err == nil && reuse {
		err = keepModTime(cachedIndex, workIndexPath)
	}
	if err != nil {
		_ = os.Remove(workIndexPath)
		return "", "", err
	}
	env := []string{"GIT_DIR=" + snapshotRepo, "GIT_WORK_TREE=" + worktreePath, "GIT_INDEX_FILE=" + workIndexPath}
	addArgs := []string{"add", "--all", "--", "."}
	if len(nested) > 0 {
		removeArgs := []string{"rm", "--cached", "-r", "--quiet", "--ignore-unmatch", "--"}
		for _, path := range nested {
			removeArgs = append(removeArgs, ":(literal)"+path)
			addArgs = append(addArgs, ":(exclude,literal)"+path)
		}
		if _, err := gitexec.Output(ctx, worktreePath, env, removeArgs...); err != nil {
			_ = os.Remove(workIndexPath)
			return "", "", err
		}
	}
	if _, err := gitexec.Output(ctx, worktreePath, env, addArgs...); err != nil {
		_ = os.Remove(workIndexPath)
		return "", "", err
	}
	tree, err := gitexec.Output(ctx, worktreePath, env, "write-tree")
	if err != nil {
		_ = os.Remove(workIndexPath)
		return "", "", err
	}
	return trimLine(tree), workIndexPath, nil
}

// keepModTime gives the copy of an index the original's mtime. git trusts
// an entry's stat data only for files older than the index; a fresh mtime
// would hide a same-size rewrite made in the tick the index was written.
func keepModTime(original, copied string) error {
	info, err := os.Stat(original)
	if err != nil {
		return err
	}
	return os.Chtimes(copied, info.ModTime(), info.ModTime())
}

// nestedWorktrees lists the repo's other worktrees inside worktreePath,
// relative to it, e.g. an agent's checkout for a subagent. Staged, each
// would be an embedded repo: a commit id instead of its changes.
func nestedWorktrees(ctx context.Context, worktreePath string) ([]string, error) {
	paths, err := worktreePaths(ctx, worktreePath)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(worktreePath)
	if err != nil {
		return nil, err
	}
	var nested []string
	for _, path := range paths {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		relative, err := filepath.Rel(root, path)
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		nested = append(nested, filepath.ToSlash(relative))
	}
	return nested, nil
}

// pathKey tells a repo's worktrees apart: a subagent's worktree shares the
// repo's snapshot repo, but staging it into the repo's cached index would
// hash every file that differs between them, each time.
func pathKey(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:6])
}

// worktreePaths lists all worktrees of the repo at dir, its main one first.
func worktreePaths(ctx context.Context, dir string) ([]string, error) {
	listing, err := gitexec.Run(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var paths []string
	for line := range strings.SplitSeq(listing, "\n") {
		if path, isWorktree := strings.CutPrefix(line, "worktree "); isWorktree {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// copyFile leaves target empty when source does not exist yet.
func copyFile(source string, target io.Writer) error {
	file, err := os.Open(source)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no cached index yet")
	}
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(target, file)
	return err
}

// ensureRepo adds the repo's object dir to the alternates on every call:
// repos of the same name from other workspaces may share the snapshot repo,
// and a moved repo leaves a stale entry behind.
func (store *SnapshotStore) ensureRepo(ctx context.Context, repo domain.WorkspaceRepo) (string, error) {
	snapshotRepo := store.snapshotRepo(repo.Name)
	alternatesPath := filepath.Join(snapshotRepo, "objects", "info", "alternates")
	if _, err := os.Stat(filepath.Join(snapshotRepo, "HEAD")); err != nil {
		if err := os.MkdirAll(store.snapshotDir, 0o755); err != nil {
			return "", err
		}
		if _, err := gitexec.Run(ctx, store.snapshotDir, "init", "--bare", "--quiet", snapshotRepo); err != nil {
			return "", err
		}
	}
	commonDir, err := gitexec.Run(ctx, repo.Path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	objectsDir := filepath.Join(commonDir, "objects")
	alternates, err := os.ReadFile(alternatesPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if slices.Contains(strings.Split(string(alternates), "\n"), objectsDir) {
		return snapshotRepo, nil
	}
	if err := os.MkdirAll(filepath.Dir(alternatesPath), 0o755); err != nil {
		return "", err
	}
	alternatesFile, err := os.OpenFile(alternatesPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, writeErr := alternatesFile.WriteString(objectsDir + "\n")
	return snapshotRepo, errors.Join(writeErr, alternatesFile.Close())
}

func (store *SnapshotStore) snapshotRepo(repoName string) string {
	return filepath.Join(store.snapshotDir, repoName+".git")
}

// Diff shares DiffRenderer's pins, so both parse a range into the same FileDiffs.
func (store *SnapshotStore) Diff(ctx context.Context, repo, from, to string) ([]domain.FileDiff, error) {
	snapshotRepo := store.snapshotRepo(repo)
	if _, err := os.Stat(snapshotRepo); err != nil {
		return nil, fmt.Errorf("no snapshots of %s: %w", repo, err)
	}
	args := append(slices.Clone(pinnedDiffConfig), "diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/")
	args = append(append(args, pinnedDiffOptions...), from, to, "--")
	output, err := gitexec.Output(ctx, snapshotRepo, nil, args...)
	if err != nil {
		return nil, err
	}
	return parseDiff(repo, output)
}

// Combine merges each step onto the result so far, with the step's From as
// the merge base, like a cherry-pick that touches no worktree.
func (store *SnapshotStore) Combine(ctx context.Context, repo, base string, steps []domain.DiffRange) (string, error) {
	snapshotRepo := store.snapshotRepo(repo)
	if _, err := os.Stat(snapshotRepo); err != nil {
		return "", fmt.Errorf("no snapshots of %s: %w", repo, err)
	}
	combined := base
	for _, step := range steps {
		if step.From == combined {
			combined = step.To
			continue
		}
		tree, conflicts, err := mergeTree(ctx, snapshotRepo, step.From, combined, step.To)
		if err != nil {
			return "", err
		}
		if len(conflicts) > 0 {
			return "", &domain.StepsConflictError{Repo: repo, Paths: conflicts}
		}
		commit, err := gitexec.Output(ctx, snapshotRepo, identityEnv(), "commit-tree", tree, "-p", combined, "-m", "butterbot combined steps")
		if err != nil {
			return "", err
		}
		combined = trimLine(commit)
	}
	return combined, nil
}

// mergeTree returns the merged tree and the paths that conflict, if any.
func mergeTree(ctx context.Context, snapshotRepo, mergeBase, ours, theirs string) (string, []string, error) {
	output, exitCode, err := gitexec.OutputAllowing(ctx, snapshotRepo, []int{1}, "merge-tree", "--write-tree", "--name-only", "--no-messages",
		"--merge-base="+mergeBase, ours, theirs)
	if err != nil {
		return "", nil, err
	}
	conflicted := exitCode == 1
	lines := strings.Split(trimLine(output), "\n")
	if !conflicted {
		return lines[0], nil, nil
	}
	var paths []string
	for _, path := range lines[1:] {
		if path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return lines[0], paths, nil
}

func identityEnv() []string {
	return []string{
		"GIT_AUTHOR_NAME=" + snapshotIdentity, "GIT_AUTHOR_EMAIL=" + snapshotIdentity,
		"GIT_COMMITTER_NAME=" + snapshotIdentity, "GIT_COMMITTER_EMAIL=" + snapshotIdentity,
	}
}

func trimLine(output string) string {
	for len(output) > 0 && (output[len(output)-1] == '\n' || output[len(output)-1] == '\r') {
		output = output[:len(output)-1]
	}
	return output
}
