package domain

// SnapshotSet maps repo names to the commits recording their worktrees.
type SnapshotSet map[string]string

type FileStatus int

const (
	FileModified FileStatus = iota
	FileAdded
	FileDeleted
)

type FileDiff struct {
	Repo string
	// OldPath is empty for an added file, NewPath for a deleted one.
	OldPath string
	NewPath string
	Status  FileStatus
	// Binary files and pure mode changes have no hunks.
	Binary bool
	Hunks  []Hunk
}

// Path is where the file is now, or was before its deletion.
func (diff FileDiff) Path() string {
	if diff.NewPath != "" {
		return diff.NewPath
	}
	return diff.OldPath
}

type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
	// Section is the enclosing function or heading git names after the range.
	Section string
	Lines   []DiffLine
}

type DiffLineKind int

const (
	LineContext DiffLineKind = iota
	LineAdded
	LineRemoved
)

// DiffLine numbers are 1-based; OldNo is 0 on added lines, NewNo on removed ones.
type DiffLine struct {
	Kind  DiffLineKind
	OldNo int
	NewNo int
	Text  string
	// NoNewlineAtEnd marks the file's last line lacking its newline.
	NoNewlineAtEnd bool
}
