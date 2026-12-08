package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// excerptContext is how many diff lines an excerpt shows around a
// comment's lines.
const excerptContext = 5

// overviewDetailLines are the selected entry's detail in width cells, with
// the editor below a draft being edited.
func (chatModel model) overviewDetailLines(width int) []string {
	page := chatModel.reviewPage
	item, selected := chatModel.selectedOverviewItem()
	if !selected {
		return nil
	}
	loaded, requested := page.diffs[""]
	key := overviewDetailKey{item: item.key(), width: width, diffDone: requested && !loaded.pending}
	var lines []string
	if page.overview != nil && page.overview.lines != nil && page.overview.key == key {
		lines = page.overview.lines
	} else {
		lines = page.buildOverviewDetail(item, width)
		if page.overview != nil {
			page.overview.key, page.overview.lines = key, lines
		}
	}
	if page.selection.composing && (item.draft != nil || item.discussionID() != "" && page.selection.pending.drafted.ReplyTo == item.discussionID()) {
		lines = append(slices.Clone(lines), "")
		lines = append(lines, chatModel.commentEditorLines(width)...)
	}
	return lines
}

func (page reviewPage) buildOverviewDetail(item overviewItem, width int) []string {
	switch {
	case item.thread != nil:
		thread := item.thread
		header := page.fileCommentHeader(thread.Path, thread.Side, thread.StartLine, thread.Line, width)
		lines := append([]string{fitLine(header, width), ""}, page.commentExcerpt(item, width)...)
		lines = append(append(lines, ""), discussionFrames(thread.Comments, threadBadges(*thread), width)...)
		return append(lines, page.replyFrames(thread.ID, width)...)
	case item.draft != nil && item.draft.Comment.Line <= 0 && item.draft.Comment.ReplyTo == "":
		lines := []string{toolStyle.Render("general comment draft, published with the review"), ""}
		return append(lines, draftFrame(item.draft.Comment.Body, width)...)
	case item.draft != nil && item.draft.Comment.Line <= 0:
		lines := []string{toolStyle.Render("reply to a general comment the forge no longer lists"), ""}
		return append(lines, draftReplyFrame(item.draft.Comment.Body, width)...)
	case item.draft != nil:
		comment := item.draft.Comment
		header := page.fileCommentHeader(comment.Path, comment.Side, comment.StartLine, comment.Line, width)
		lines := append([]string{fitLine(header, width), ""}, page.commentExcerpt(item, width)...)
		return append(append(lines, ""), draftFrame(comment.Body, width, page.staleBadges(*item.draft)...)...)
	case item.general != nil:
		lines := []string{toolStyle.Render("general comment"), ""}
		badges := generalBadges(*item.general)
		if len(item.general.Comments) == 0 {
			return append(lines, fitLine(strings.Join(badges, dimStyle.Render(" · ")), width))
		}
		lines = append(lines, discussionFrames(item.general.Comments, badges, width)...)
		return append(lines, page.replyFrames(item.general.ID, width)...)
	}
	return page.descriptionDetail(width)
}

func threadBadges(thread domain.Thread) []string {
	var badges []string
	if thread.Outdated {
		badges = append(badges, warningStyle.Render("outdated"))
	}
	if thread.Resolved {
		badges = append(badges, doneStyle.Render("✓ resolved"))
	}
	return badges
}

func generalBadges(general domain.GeneralComment) []string {
	var badges []string
	if verdict, style := verdictBadge(general.Verdict); verdict != "" {
		badges = append(badges, style.Render(verdict))
	}
	if general.Resolved {
		badges = append(badges, doneStyle.Render("✓ resolved"))
	}
	return badges
}

func (page reviewPage) fileCommentHeader(path string, side domain.DiffSide, startLine, line int, width int) string {
	return lipgloss.NewStyle().Bold(true).Render(truncate(path, max(width-16, 8))) + dimStyle.Render(" · ") + toolStyle.Render(lineLabel(side, startLine, line))
}

// descriptionDetail is the merge request's headline over its description,
// or without one why, over the branch's commits.
func (page reviewPage) descriptionDetail(width int) []string {
	mergeRequest, err := page.review.MergeRequest()
	if err != nil {
		lines := append(styledBlock(page.noMergeRequestReason(err), width, warningStyle), "")
		return append(lines, page.commitLines(width)...)
	}
	state := mergeRequest.State
	if mergeRequest.Draft {
		state = "draft"
	}
	lines := styledBlock(mergeRequestLabel(mergeRequest)+" "+mergeRequest.Title, width, lipgloss.NewStyle().Bold(true))
	lines = append(lines, dimStyle.Render(truncate("@"+mergeRequest.Author+" · "+state+" · "+mergeRequest.SourceBranch+" → "+mergeRequest.TargetBranch, width)))
	if mergeRequest.WebURL != "" {
		lines = append(lines, dimStyle.Render(truncate(mergeRequest.WebURL, width)))
	}
	lines = append(lines, "")
	if strings.TrimSpace(mergeRequest.Description) == "" {
		return append(lines, dimStyle.Render("No description."))
	}
	return append(lines, strings.Split(renderMarkdown(mergeRequest.Description, width), "\n")...)
}

// commitLines lists the branch's commits, ↑ on those the merge request's
// head lacks.
func (page reviewPage) commitLines(width int) []string {
	commits := page.history().Commits
	lines := []string{lipgloss.NewStyle().Bold(true).Underline(true).Render(fmt.Sprintf("Commits (%d)", len(commits)))}
	unpushed := page.unpushed()
	for _, commit := range commits {
		mark := ""
		if unpushed[commit.SHA] {
			mark = warningStyle.Render("↑ ")
		}
		lines = append(lines, fitLine(toolStyle.Render(shortSHA(commit.SHA))+" "+mark+commit.Subject, width))
	}
	return lines
}

// commentExcerpt is the diff around a file comment's lines: from All
// changes while they are in it, else from the hunk the forge stored with
// the thread.
func (page reviewPage) commentExcerpt(item overviewItem, width int) []string {
	path, side, startLine, line, _ := item.anchor()
	if startLine <= 0 || startLine > line {
		startLine = line
	}
	mark := threadMark
	if item.draft != nil {
		mark = draftMark
	}
	loaded, requested := page.diffs[""]
	switch {
	case !requested || loaded.pending:
		return []string{dimStyle.Render("loading diff…")}
	case loaded.err != nil:
		return styledBlock("All changes: "+loaded.err.Error(), width, errorStyle)
	}
	if excerpt := diffExcerpt(loaded.diff, path, side, startLine, line, mark, width); excerpt != nil {
		if item.thread != nil && item.thread.Outdated {
			return append([]string{dimStyle.Render(truncate("outdated: these lines may have changed since", width))}, excerpt...)
		}
		return excerpt
	}
	if item.thread != nil && item.thread.Hunk != "" {
		label := warningStyle.Render(truncate("old state, as the forge stored it", width))
		return append([]string{label}, storedHunkExcerpt(item.thread.Hunk, side, startLine, line, mark, width)...)
	}
	return []string{dimStyle.Render("lines no longer in the diff")}
}

// sideNumber is a diff line's number on a side; false when the side lacks
// the line.
func sideNumber(diffLine domain.DiffLine, side domain.DiffSide) (int, bool) {
	if side == domain.SideOld {
		return diffLine.OldNo, diffLine.Kind != domain.LineAdded
	}
	return diffLine.NewNo, diffLine.Kind != domain.LineRemoved
}

// diffExcerpt shows the side's lines startLine..line of path with
// excerptContext lines around them, as the host coloured them, each hunk
// under its header and hunks apart by a rule; nil when the diff has none
// of the lines.
func diffExcerpt(diff domain.RenderedDiff, path string, side domain.DiffSide, startLine, line int, mark commentMark, width int) []string {
	fileIndex := slices.IndexFunc(diff.Files, func(file domain.FileDiff) bool {
		return file.Path() == path || side == domain.SideOld && file.OldPath == path
	})
	if fileIndex < 0 {
		return nil
	}
	file := diff.Files[fileIndex]
	rows := fileRows(diff, fileIndex)
	commented := func(row domain.DiffRow) bool {
		if row.Kind != domain.RowLine {
			return false
		}
		number, onSide := sideNumber(file.Hunks[row.Hunk].Lines[row.Line], side)
		return onSide && number >= startLine && number <= line
	}
	var lineRows []int
	first, last := -1, -1
	for index, row := range rows {
		if row.Kind != domain.RowLine && row.Kind != domain.RowNoNewline {
			continue
		}
		if commented(row) {
			if first < 0 {
				first = len(lineRows)
			}
			last = len(lineRows)
		}
		lineRows = append(lineRows, index)
	}
	if first < 0 {
		return nil
	}
	textWidth := max(width-diffGutterWidth, 1)
	var lines []string
	shownHunk := -1
	for position := max(first-excerptContext, 0); position <= min(last+excerptContext, len(lineRows)-1); position++ {
		row := rows[lineRows[position]]
		if row.Hunk != shownHunk {
			if shownHunk >= 0 {
				lines = append(lines, dimStyle.Render(strings.Repeat("┄", width)))
			}
			if header := slices.IndexFunc(rows, func(candidate domain.DiffRow) bool {
				return candidate.Kind == domain.RowHunkHeader && candidate.Hunk == row.Hunk
			}); header >= 0 {
				lines = append(lines, "  "+fitLine(rowText(rows[header]), textWidth))
			}
			shownHunk = row.Hunk
		}
		marker := " "
		if commented(row) {
			marker = renderMark(mark)
		}
		lines = append(lines, " "+marker+fitLine(rowText(row), textWidth))
	}
	return lines
}

var storedHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// storedHunkExcerpt shows a forge's stored hunk around the side's lines
// startLine..line, or its end, where the forge's hunk ends on the
// commented line, when it lacks them.
func storedHunkExcerpt(hunk string, side domain.DiffSide, startLine, line int, mark commentMark, width int) []string {
	hunkRows := strings.Split(strings.TrimRight(strings.ReplaceAll(hunk, "\r\n", "\n"), "\n"), "\n")
	commentedRows := make([]bool, len(hunkRows))
	first, last := -1, -1
	var oldNumber, newNumber int
	for index, hunkRow := range hunkRows {
		if match := storedHunkHeader.FindStringSubmatch(hunkRow); match != nil {
			oldNumber, _ = strconv.Atoi(match[1])
			newNumber, _ = strconv.Atoi(match[2])
			continue
		}
		if hunkRow == "" || hunkRow[0] == '\\' {
			continue
		}
		onOld := hunkRow[0] != '+'
		onNew := hunkRow[0] != '-'
		number, onSide := newNumber, onNew
		if side == domain.SideOld {
			number, onSide = oldNumber, onOld
		}
		if onSide && number >= startLine && number <= line {
			commentedRows[index] = true
			if first < 0 {
				first = index
			}
			last = index
		}
		if onOld {
			oldNumber++
		}
		if onNew {
			newNumber++
		}
	}
	if first < 0 {
		first, last = max(len(hunkRows)-1-excerptContext, 0), len(hunkRows)-1
	}
	textWidth := max(width-diffGutterWidth, 1)
	var lines []string
	for index := max(first-excerptContext, 0); index <= min(last+excerptContext, len(hunkRows)-1); index++ {
		hunkRow := hunkRows[index]
		style := lipgloss.NewStyle()
		switch {
		case strings.HasPrefix(hunkRow, "@@"):
			style = toolStyle
		case strings.HasPrefix(hunkRow, "+"):
			style = addedStyle
		case strings.HasPrefix(hunkRow, "-"):
			style = removedStyle
		case strings.HasPrefix(hunkRow, "\\"):
			style = dimStyle
		}
		marker := " "
		if commentedRows[index] {
			marker = renderMark(mark)
		}
		lines = append(lines, " "+marker+style.Render(fitLine(plainText(hunkRow), textWidth)))
	}
	return lines
}
