package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitexec"
)

// DiffRenderer runs git with the host user's config (HOME, XDG) against the
// snapshot repos, which have no worktree: GIT_DIR plus commit ranges.
type DiffRenderer struct {
	snapshotDir string
}

var _ port.DiffRenderer = (*DiffRenderer)(nil)

func NewDiffRenderer(snapshotDir string) *DiffRenderer {
	return &DiffRenderer{snapshotDir: snapshotDir}
}

// pinnedDiffConfig fixes what the user's config could change about the
// lines themselves; colours and hunk choice (diff.algorithm) stay theirs.
var pinnedDiffConfig = []string{"-c", "core.quotePath=false", "-c", "diff.suppressBlankEmpty=false"}

var pinnedDiffOptions = []string{"--no-ext-diff", "--no-textconv", "--no-renames", "--unified=3"}

func (renderer *DiffRenderer) RenderRange(ctx context.Context, diffRange domain.DiffRange) (domain.RenderedDiff, error) {
	snapshotRepo, err := renderer.snapshotRepo(diffRange.Repo)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	env := []string{"GIT_DIR=" + snapshotRepo}
	diffArgs := func(colorFlag string) []string {
		args := append(append([]string{}, pinnedDiffConfig...), "diff", colorFlag, "--src-prefix=a/", "--dst-prefix=b/")
		args = append(append(args, pinnedDiffOptions...), diffRange.From, diffRange.To, "--")
		if diffRange.Path != "" {
			args = append(args, diffRange.Path)
		}
		return args
	}
	plain, err := gitexec.Output(ctx, snapshotRepo, env, diffArgs("--no-color")...)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	colored, err := gitexec.Output(ctx, snapshotRepo, env, diffArgs("--color=always")...)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	rendered, err := render(ctx, diffRange.Repo, plain, colored, snapshotRepo, env)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	rendered.Snapshot = diffRange.To
	return rendered, nil
}

// RenderChange diffs two temp files with `diff --no-index`, named a/<path>
// and b/<path> so the headers read like a repo diff and the filter can pick
// a syntax by file name.
func (renderer *DiffRenderer) RenderChange(ctx context.Context, change domain.FileChange) (domain.RenderedDiff, error) {
	scratchDir, err := os.MkdirTemp("", "butterbot-diff-")
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	defer os.RemoveAll(scratchDir)
	relativePath := strings.TrimLeft(filepath.Clean("/"+change.Path), "/")
	if relativePath == "" {
		relativePath = "file"
	}
	oldPath := filepath.Join("a", relativePath)
	newPath := filepath.Join("b", relativePath)
	if change.Created {
		oldPath = os.DevNull
	} else if err := writeScratchFile(filepath.Join(scratchDir, oldPath), change.Before); err != nil {
		return domain.RenderedDiff{}, err
	}
	if err := writeScratchFile(filepath.Join(scratchDir, newPath), change.After); err != nil {
		return domain.RenderedDiff{}, err
	}
	diffArgs := func(colorFlag string) []string {
		args := append(append([]string{}, pinnedDiffConfig...), "diff", "--no-index", colorFlag, "--no-prefix")
		return append(append(args, pinnedDiffOptions...), "--", oldPath, newPath)
	}
	plain, err := noIndexDiff(ctx, scratchDir, diffArgs("--no-color"))
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	colored, err := noIndexDiff(ctx, scratchDir, diffArgs("--color=always"))
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	return render(ctx, "", plain, colored, scratchDir, nil)
}

// HostView passes side-by-side as `-c`: delta reads GIT_CONFIG_PARAMETERS,
// but not GIT_CONFIG_COUNT, and DELTA_FEATURES=+side-by-side garbles it.
func (renderer *DiffRenderer) HostView(ctx context.Context, diffRange domain.DiffRange, sideBySide bool) (domain.HostCommand, error) {
	snapshotRepo, err := renderer.snapshotRepo(diffRange.Repo)
	if err != nil {
		return domain.HostCommand{}, err
	}
	env := []string{"GIT_DIR=" + snapshotRepo}
	pager, err := diffPager(ctx, snapshotRepo, env)
	if err != nil {
		return domain.HostCommand{}, err
	}
	argv := []string{"git"}
	if isDelta(pager) {
		// delta quits at once on a diff that fits the screen, and the TUI
		// then covers it again before it could be read.
		argv = append(argv, "-c", "delta.paging=always")
	}
	if sideBySide {
		if !isDelta(pager) {
			return domain.HostCommand{}, fmt.Errorf("pager %q: %w", pager, domain.ErrNoSideBySide)
		}
		argv = append(argv, "-c", "delta.side-by-side=true")
	}
	argv = append(argv, "diff", diffRange.From, diffRange.To, "--")
	if diffRange.Path != "" {
		argv = append(argv, diffRange.Path)
	}
	return domain.HostCommand{Argv: argv, Env: env, Dir: snapshotRepo}, nil
}

func (renderer *DiffRenderer) snapshotRepo(repo string) (string, error) {
	snapshotRepo := filepath.Join(renderer.snapshotDir, repo+".git")
	if _, err := os.Stat(snapshotRepo); err != nil {
		return "", fmt.Errorf("no snapshots of %s: %w", repo, err)
	}
	return snapshotRepo, nil
}

// render prefers the filter's lines, then git's colours, then the plain
// diff, taking each only if it kept one line per plain line.
func render(ctx context.Context, repo, plain, colored, dir string, env []string) (domain.RenderedDiff, error) {
	files, err := parseDiff(repo, plain)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	plainLines := splitLines(plain)
	rows, err := layoutRows(files, plainLines)
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	rendered := domain.RenderedDiff{Files: files, Rows: rows, Coloring: domain.DiffUncolored}
	coloredLines := splitLines(colored)
	if len(coloredLines) != len(plainLines) {
		rendered.Fallback = fmt.Sprintf("git's coloured diff has %d lines, the plain one %d", len(coloredLines), len(plainLines))
		fillColored(rows, plainLines)
		return rendered, nil
	}
	rendered.Coloring = domain.DiffColoredByGit
	if len(plainLines) == 0 {
		return rendered, nil
	}
	filter, err := gitexec.Output(ctx, dir, env, "config", "--default=", "--get", "interactive.diffFilter")
	if err != nil {
		return domain.RenderedDiff{}, err
	}
	filter = strings.TrimSpace(filter)
	if filter != "" {
		filteredLines, err := runFilter(ctx, filter, dir, env, colored)
		switch {
		case err != nil:
			rendered.Fallback = err.Error()
		case len(filteredLines) != len(plainLines):
			rendered.Fallback = fmt.Sprintf("diff filter %q turned %d lines into %d", filter, len(plainLines), len(filteredLines))
		default:
			rendered.Coloring = domain.DiffColoredByFilter
			coloredLines = filteredLines
		}
	}
	fillColored(rows, coloredLines)
	return rendered, nil
}

func fillColored(rows []domain.DiffRow, lines []string) {
	for index := range rows {
		rows[index].Colored = lines[index]
	}
}

// layoutRows assigns every plain line to the file, hunk and line parseDiff
// made of it; a "\" line always directly follows the line it marks.
func layoutRows(files []domain.FileDiff, lines []string) ([]domain.DiffRow, error) {
	rows := make([]domain.DiffRow, 0, len(lines))
	add := func(kind domain.DiffRowKind, file, hunk, line int) {
		rows = append(rows, domain.DiffRow{Kind: kind, File: file, Hunk: hunk, Line: line, Plain: lines[len(rows)]})
	}
	for fileIndex, file := range files {
		if len(rows) >= len(lines) || !strings.HasPrefix(lines[len(rows)], "diff --git ") {
			return nil, fmt.Errorf("diff layout: file %d does not start at line %d", fileIndex, len(rows)+1)
		}
		add(domain.RowFileHeader, fileIndex, -1, -1)
		for len(rows) < len(lines) && !strings.HasPrefix(lines[len(rows)], "@@ ") && !strings.HasPrefix(lines[len(rows)], "diff --git ") {
			add(domain.RowFileHeader, fileIndex, -1, -1)
		}
		for hunkIndex, hunk := range file.Hunks {
			if len(rows) >= len(lines) || !strings.HasPrefix(lines[len(rows)], "@@ ") {
				return nil, fmt.Errorf("diff layout: hunk %d of file %d does not start at line %d", hunkIndex, fileIndex, len(rows)+1)
			}
			add(domain.RowHunkHeader, fileIndex, hunkIndex, -1)
			for lineIndex := range hunk.Lines {
				if len(rows) >= len(lines) {
					return nil, fmt.Errorf("diff layout: hunk %d of file %d ends early", hunkIndex, fileIndex)
				}
				add(domain.RowLine, fileIndex, hunkIndex, lineIndex)
				if len(rows) < len(lines) && strings.HasPrefix(lines[len(rows)], `\`) {
					add(domain.RowNoNewline, fileIndex, hunkIndex, lineIndex)
				}
			}
		}
	}
	if len(rows) != len(lines) {
		return nil, fmt.Errorf("diff layout: %d of %d lines left over", len(lines)-len(rows), len(lines))
	}
	return rows, nil
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// runFilter runs the filter through sh as git does for interactive.diffFilter.
func runFilter(ctx context.Context, filter, dir string, env []string, input string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", filter)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("diff filter %q: %w: %s", filter, err, strings.TrimSpace(stderr.String()))
	}
	return splitLines(string(output)), nil
}

// noIndexDiff accepts exit code 1, which `diff --no-index` uses for "files differ".
func noIndexDiff(ctx context.Context, dir string, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		err = nil
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(output), nil
}

func writeScratchFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o600)
}

// diffPager resolves the pager the way git picks it for `git diff`:
// pager.diff when it names a command, else GIT_PAGER, core.pager, PAGER.
func diffPager(ctx context.Context, snapshotRepo string, env []string) (string, error) {
	configured, err := gitexec.Output(ctx, snapshotRepo, env, "config", "--default=", "--get", "pager.diff")
	if err != nil {
		return "", err
	}
	configured = strings.TrimSpace(configured)
	if configured != "" && !isBoolean(configured) {
		return configured, nil
	}
	pager, err := gitexec.Output(ctx, snapshotRepo, env, "var", "GIT_PAGER")
	return strings.TrimSpace(pager), err
}

func isBoolean(value string) bool {
	switch strings.ToLower(value) {
	case "true", "false", "yes", "no", "on", "off", "1", "0":
		return true
	}
	return false
}

func isDelta(pager string) bool {
	fields := strings.Fields(pager)
	return len(fields) > 0 && filepath.Base(fields[0]) == "delta"
}
