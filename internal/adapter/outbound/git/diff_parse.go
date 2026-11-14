package git

import (
	"fmt"
	"strconv"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// parseDiff reads `git diff` output made with a/ and b/ prefixes and
// without renames. A hunk's line counts decide where it ends, so content
// lines such as "--- x" are never taken for headers.
func parseDiff(repo, output string) ([]domain.FileDiff, error) {
	var files []domain.FileDiff
	var file *domain.FileDiff
	var hunk *domain.Hunk
	oldLeft, newLeft, oldNo, newNo := 0, 0, 0, 0
	lines := strings.Split(output, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for number, line := range lines {
		if hunk != nil && (oldLeft > 0 || newLeft > 0) {
			diffLine := domain.DiffLine{}
			switch {
			case strings.HasPrefix(line, " "):
				diffLine = domain.DiffLine{Kind: domain.LineContext, OldNo: oldNo, NewNo: newNo}
				oldNo, newNo, oldLeft, newLeft = oldNo+1, newNo+1, oldLeft-1, newLeft-1
			case strings.HasPrefix(line, "-"):
				diffLine = domain.DiffLine{Kind: domain.LineRemoved, OldNo: oldNo}
				oldNo, oldLeft = oldNo+1, oldLeft-1
			case strings.HasPrefix(line, "+"):
				diffLine = domain.DiffLine{Kind: domain.LineAdded, NewNo: newNo}
				newNo, newLeft = newNo+1, newLeft-1
			case strings.HasPrefix(line, `\`):
				markNoNewline(hunk)
				continue
			default:
				return nil, fmt.Errorf("diff line %d: unexpected %q inside a hunk", number+1, line)
			}
			diffLine.Text = line[1:]
			hunk.Lines = append(hunk.Lines, diffLine)
			continue
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			files = append(files, domain.FileDiff{Repo: repo})
			file, hunk = &files[len(files)-1], nil
			path := headerPath(strings.TrimPrefix(line, "diff --git "))
			file.OldPath, file.NewPath = path, path
		case file == nil:
			return nil, fmt.Errorf("diff line %d: %q before any file header", number+1, line)
		case strings.HasPrefix(line, `\`) && hunk != nil:
			markNoNewline(hunk)
		case strings.HasPrefix(line, "new file mode"):
			file.Status = domain.FileAdded
		case strings.HasPrefix(line, "deleted file mode"):
			file.Status = domain.FileDeleted
		case strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch":
			file.Binary = true
		case strings.HasPrefix(line, "--- "):
			file.OldPath = sidePath(strings.TrimPrefix(line, "--- "), "a/")
		case strings.HasPrefix(line, "+++ "):
			file.NewPath = sidePath(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "@@ "):
			parsed, err := parseHunkHeader(line)
			if err != nil {
				return nil, fmt.Errorf("diff line %d: %w", number+1, err)
			}
			file.Hunks = append(file.Hunks, parsed)
			hunk = &file.Hunks[len(file.Hunks)-1]
			oldLeft, newLeft, oldNo, newNo = hunk.OldLines, hunk.NewLines, hunk.OldStart, hunk.NewStart
		}
	}
	for index := range files {
		switch files[index].Status {
		case domain.FileAdded:
			files[index].OldPath = ""
		case domain.FileDeleted:
			files[index].NewPath = ""
		}
	}
	return files, nil
}

func markNoNewline(hunk *domain.Hunk) {
	if len(hunk.Lines) > 0 {
		hunk.Lines[len(hunk.Lines)-1].NoNewlineAtEnd = true
	}
}

// headerPath reads "a/P b/P", which is unambiguous without renames as both
// halves name the same path; files with ---/+++ lines override it.
func headerPath(header string) string {
	if strings.HasPrefix(header, `"`) {
		quoted, rest, found := strings.Cut(header[1:], `" `)
		if found && strings.HasPrefix(rest, `"b/`) {
			if path, err := strconv.Unquote(`"` + quoted + `"`); err == nil {
				return strings.TrimPrefix(path, "a/")
			}
		}
		return ""
	}
	pathLength := (len(header) - len("a/ b/")) / 2
	if pathLength <= 0 || header[2+pathLength:] != " b/"+header[2:2+pathLength] {
		return ""
	}
	return header[2 : 2+pathLength]
}

// sidePath reads a ---/+++ path; git appends a tab to paths with spaces and
// quotes ones with special characters.
func sidePath(value, prefix string) string {
	value = strings.TrimSuffix(value, "\t")
	if value == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(value, `"`) {
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = unquoted
		}
	}
	return strings.TrimPrefix(value, prefix)
}

// parseHunkHeader reads "@@ -oldStart[,oldLines] +newStart[,newLines] @@ section".
func parseHunkHeader(line string) (domain.Hunk, error) {
	ranges, section, found := strings.Cut(strings.TrimPrefix(line, "@@ "), " @@")
	oldRange, newRange, spaced := strings.Cut(ranges, " ")
	if !found || !spaced || !strings.HasPrefix(oldRange, "-") || !strings.HasPrefix(newRange, "+") {
		return domain.Hunk{}, fmt.Errorf("malformed hunk header %q", line)
	}
	oldStart, oldLines, err := parseRange(oldRange[1:])
	if err != nil {
		return domain.Hunk{}, err
	}
	newStart, newLines, err := parseRange(newRange[1:])
	if err != nil {
		return domain.Hunk{}, err
	}
	return domain.Hunk{
		OldStart: oldStart, OldLines: oldLines,
		NewStart: newStart, NewLines: newLines,
		Section: strings.TrimPrefix(section, " "),
	}, nil
}

// parseRange reads "start[,count]"; a missing count means one line.
func parseRange(value string) (int, int, error) {
	startText, countText, hasCount := strings.Cut(value, ",")
	start, err := strconv.Atoi(startText)
	if err != nil {
		return 0, 0, fmt.Errorf("hunk range %q: %w", value, err)
	}
	if !hasCount {
		return start, 1, nil
	}
	count, err := strconv.Atoi(countText)
	if err != nil {
		return 0, 0, fmt.Errorf("hunk range %q: %w", value, err)
	}
	return start, count, nil
}
