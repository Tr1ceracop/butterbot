package domain

import (
	"slices"
	"strings"
)

// locateContext is how many unchanged lines a located hunk shows around a change.
const locateContext = 3

// changedRegion is a run of the file's lines, now [newStart, newEnd),
// that replaced the lines old.
type changedRegion struct {
	newStart, newEnd int
	old              []string
}

// WrittenFile is a write's change: every line of content added.
func WrittenFile(path, content string) FileEdit {
	lines := splitContent(content)
	hunk := Hunk{NewStart: 1, NewLines: len(lines)}
	if len(lines) == 0 {
		hunk.NewStart = 0
	}
	for index, line := range lines {
		hunk.Lines = append(hunk.Lines, DiffLine{Kind: LineAdded, NewNo: index + 1, Text: line})
	}
	markNoNewline(hunk.Lines, content)
	edit := FileEdit{Path: path, Created: true}
	if len(lines) > 0 {
		edit.Hunks = []Hunk{hunk}
	}
	return edit
}

// LocateEdits finds where text edits landed in content, the file after
// them, for agents that report an edit without its patch. Each edit's New
// is searched for, every match for ReplaceAll; false when one is empty or
// not found, as then the line numbers are unknown.
func LocateEdits(path, content string, edits []TextEdit) (FileEdit, bool) {
	var regions []changedRegion
	for _, edit := range edits {
		if edit.New == "" {
			return FileEdit{}, false
		}
		found := false
		for searchFrom := 0; searchFrom <= len(content); {
			offset := strings.Index(content[searchFrom:], edit.New)
			if offset < 0 {
				break
			}
			start := searchFrom + offset
			regions = append(regions, regionOf(content, start, start+len(edit.New), edit.Old))
			found = true
			if !edit.ReplaceAll {
				break
			}
			searchFrom = start + len(edit.New)
		}
		if !found {
			return FileEdit{}, false
		}
	}
	slices.SortFunc(regions, func(first, second changedRegion) int { return first.newStart - second.newStart })
	regions = dropOverlaps(regions)
	lines := splitContent(content)
	edit := FileEdit{Path: path, Hunks: hunksOf(lines, regions)}
	if len(edit.Hunks) > 0 {
		last := &edit.Hunks[len(edit.Hunks)-1]
		markNoNewline(last.Lines, content)
	}
	return edit, true
}

// regionOf widens the replaced text start..end to whole lines and drops the
// lines that read the same before and after.
func regionOf(content string, start, end int, old string) changedRegion {
	lineStart := strings.LastIndex(content[:start], "\n") + 1
	lineEnd := len(content)
	if end > lineStart && content[end-1] == '\n' {
		lineEnd = end
	} else if newline := strings.Index(content[end:], "\n"); newline >= 0 {
		lineEnd = end + newline + 1
	}
	newLines := splitContent(content[lineStart:lineEnd])
	oldLines := splitContent(content[lineStart:start] + old + content[end:lineEnd])
	firstLine := strings.Count(content[:lineStart], "\n")
	same := 0
	for same < len(newLines) && same < len(oldLines) && newLines[same] == oldLines[same] {
		same++
	}
	sameAtEnd := 0
	for sameAtEnd < len(newLines)-same && sameAtEnd < len(oldLines)-same &&
		newLines[len(newLines)-1-sameAtEnd] == oldLines[len(oldLines)-1-sameAtEnd] {
		sameAtEnd++
	}
	return changedRegion{
		newStart: firstLine + same,
		newEnd:   firstLine + len(newLines) - sameAtEnd,
		old:      oldLines[same : len(oldLines)-sameAtEnd],
	}
}

func dropOverlaps(regions []changedRegion) []changedRegion {
	var kept []changedRegion
	for _, region := range regions {
		if len(kept) > 0 && region.newStart < kept[len(kept)-1].newEnd {
			continue
		}
		if region.newStart == region.newEnd && len(region.old) == 0 {
			continue
		}
		kept = append(kept, region)
	}
	return kept
}

// hunksOf groups regions whose contexts touch into one hunk, as git does.
func hunksOf(lines []string, regions []changedRegion) []Hunk {
	var hunks []Hunk
	// shift is how many more lines the file has now than before, above the
	// line being numbered.
	shift := 0
	for groupStart := 0; groupStart < len(regions); {
		groupEnd := groupStart + 1
		for groupEnd < len(regions) && regions[groupEnd].newStart-regions[groupEnd-1].newEnd <= 2*locateContext {
			groupEnd++
		}
		group := regions[groupStart:groupEnd]
		contextStart := max(group[0].newStart-locateContext, 0)
		contextEnd := min(group[len(group)-1].newEnd+locateContext, len(lines))
		hunk := Hunk{NewStart: contextStart + 1, OldStart: contextStart + 1 - shift}
		context := func(lineIndex int) {
			hunk.Lines = append(hunk.Lines, DiffLine{Kind: LineContext, NewNo: lineIndex + 1, OldNo: lineIndex + 1 - shift, Text: lines[lineIndex]})
		}
		lineIndex := contextStart
		for _, region := range group {
			for ; lineIndex < region.newStart; lineIndex++ {
				context(lineIndex)
			}
			oldNo := region.newStart + 1 - shift
			for offset, text := range region.old {
				hunk.Lines = append(hunk.Lines, DiffLine{Kind: LineRemoved, OldNo: oldNo + offset, Text: text})
			}
			for ; lineIndex < region.newEnd; lineIndex++ {
				hunk.Lines = append(hunk.Lines, DiffLine{Kind: LineAdded, NewNo: lineIndex + 1, Text: lines[lineIndex]})
			}
			shift += (region.newEnd - region.newStart) - len(region.old)
		}
		for ; lineIndex < contextEnd; lineIndex++ {
			context(lineIndex)
		}
		for _, line := range hunk.Lines {
			if line.Kind != LineAdded {
				hunk.OldLines++
			}
			if line.Kind != LineRemoved {
				hunk.NewLines++
			}
		}
		hunks = append(hunks, hunk)
		groupStart = groupEnd
	}
	return hunks
}

func splitContent(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

// markNoNewline marks the last line of content when the file lacks a final
// newline and lines ends with that line.
func markNoNewline(lines []DiffLine, content string) {
	if content == "" || strings.HasSuffix(content, "\n") || len(lines) == 0 {
		return
	}
	last := &lines[len(lines)-1]
	if last.Kind != LineRemoved && last.NewNo == strings.Count(content, "\n")+1 {
		last.NoNewlineAtEnd = true
	}
}
