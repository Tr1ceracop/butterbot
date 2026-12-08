package gitlab

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

type lineKind int

const (
	// lineUnlocated: the file's hunks are unknown, only the commented side's number is.
	lineUnlocated lineKind = iota
	lineAdded
	lineRemoved
	lineUnchanged
)

// diffLine is a line located in a file's diff. OldLine and NewLine are
// GitLab's counters at the line: for an added line OldLine is the next old
// line, for a removed one NewLine the next new line, as line codes take them.
type diffLine struct {
	Kind    lineKind
	OldLine int
	NewLine int
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// locateLine finds line, numbered in side's version, in a file's hunks.
// Lines between hunks are unchanged, shifted by the hunks before them.
func locateLine(hunks string, side domain.DiffSide, line int) diffLine {
	if hunks == "" {
		if side == domain.SideOld {
			return diffLine{Kind: lineUnlocated, OldLine: line}
		}
		return diffLine{Kind: lineUnlocated, NewLine: line}
	}
	unchangedAt := func(shift int) diffLine {
		if side == domain.SideOld {
			return diffLine{Kind: lineUnchanged, OldLine: line, NewLine: line + shift}
		}
		return diffLine{Kind: lineUnchanged, OldLine: line - shift, NewLine: line}
	}
	oldCounter, newCounter := 1, 1
	for _, text := range strings.Split(hunks, "\n") {
		if header := hunkHeader.FindStringSubmatch(text); header != nil {
			oldStart, _ := strconv.Atoi(header[1])
			newStart, _ := strconv.Atoi(header[2])
			if side == domain.SideOld && line < oldStart || side == domain.SideNew && line < newStart {
				return unchangedAt(newCounter - oldCounter)
			}
			oldCounter, newCounter = oldStart, newStart
			continue
		}
		if text == "" {
			continue
		}
		switch text[0] {
		case '+':
			if side == domain.SideNew && newCounter == line {
				return diffLine{Kind: lineAdded, OldLine: oldCounter, NewLine: newCounter}
			}
			newCounter++
		case '-':
			if side == domain.SideOld && oldCounter == line {
				return diffLine{Kind: lineRemoved, OldLine: oldCounter, NewLine: newCounter}
			}
			oldCounter++
		case '\\':
		default:
			if side == domain.SideOld && oldCounter == line || side == domain.SideNew && newCounter == line {
				return diffLine{Kind: lineUnchanged, OldLine: oldCounter, NewLine: newCounter}
			}
			oldCounter++
			newCounter++
		}
	}
	return unchangedAt(newCounter - oldCounter)
}

// lineCode is GitLab's key of a diff line: sha1(path)_old_new.
func lineCode(path string, line diffLine) string {
	digest := sha1.Sum([]byte(path))
	return fmt.Sprintf("%s_%d_%d", hex.EncodeToString(digest[:]), line.OldLine, line.NewLine)
}
