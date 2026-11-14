package domain

import "errors"

// ErrNoSideBySide: the host's diff pager has no side-by-side mode we know of.
var ErrNoSideBySide = errors.New("the host's diff pager has no side-by-side mode")

// DiffRange selects a diff between two commits of a workspace repo's snapshot store.
// An empty Path means every file.
type DiffRange struct {
	Repo string
	From string
	To   string
	Path string
}

// FileChange is an edit that exists nowhere as a commit, e.g. a permission preview.
type FileChange struct {
	Path   string
	Before string
	After  string
	// Created marks a file that did not exist; Before is then ignored.
	Created bool
}

type DiffColoring int

const (
	DiffUncolored DiffColoring = iota
	// DiffColoredByGit: git's colours from the host config (color.diff.*, diff.colorMoved).
	DiffColoredByGit
	// DiffColoredByFilter: git's colours piped through the host's interactive.diffFilter.
	DiffColoredByFilter
)

type DiffRowKind int

const (
	// RowFileHeader is any line before a file's first hunk: "diff --git", "index", "---", "Binary files", ….
	RowFileHeader DiffRowKind = iota
	RowHunkHeader
	// RowLine is one DiffLine.
	RowLine
	// RowNoNewline is git's "\ No newline at end of file" after the line it marks.
	RowNoNewline
)

// DiffRow is one line of the unified diff. File indexes RenderedDiff.Files,
// Hunk that file's Hunks and Line that hunk's Lines; each is -1 where the row has none.
type DiffRow struct {
	Kind    DiffRowKind
	File    int
	Hunk    int
	Line    int
	Plain   string
	Colored string
}

// RenderedDiff is a diff coloured like the host shows it, row for row
// aligned with the plain diff that Files was parsed from.
type RenderedDiff struct {
	Files    []FileDiff
	Rows     []DiffRow
	Coloring DiffColoring
	// Fallback says why a stronger colouring was dropped, e.g. a diff filter
	// that changed the line count; empty when none was.
	Fallback string
	// Snapshot is the commit of the diff's new side; empty for a FileChange.
	Snapshot string
}

// HostCommand is a process for the host's terminal. Env is added to the
// caller's environment.
type HostCommand struct {
	Argv []string
	Env  []string
	Dir  string
}
