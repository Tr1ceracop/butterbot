package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// Basic ANSI colours, so the TUI follows the terminal's theme.
var (
	userStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("4"))
	dimStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	toolStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	errorStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	warningStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	addedStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	removedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	cardStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(0, 1)
	cardTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("5"))
)

type itemKind int

const (
	userItem itemKind = iota
	commentsItem
	replyItem
	groupItem
	turnItem
	warningItem
)

type item struct {
	kind     itemKind
	text     string
	comments []domain.ReviewComment
	group    *toolGroup
	turn     domain.Turn

	// rendered caches the item at renderedWidth; zero width means stale.
	// Copies of the model share it through the items slice, which is safe
	// because it only ever holds what renderItem returns for the item.
	rendered       string
	renderedWidth  int
	renderedMarked bool
}

// transcript is the chat as shown: entries from the log and warnings, with
// tool calls folded into groups and subagent calls into the call that
// started them.
type transcript struct {
	items []item
	// calls finds a call's group by its id, for results and subagent calls.
	calls map[string]*toolCall
	// rootDir is cut from paths, which tools report absolute.
	rootDir string
}

func (transcript *transcript) add(entry domain.ChatEntry) {
	switch entry := entry.(type) {
	case domain.UserText:
		transcript.items = append(transcript.items, item{kind: userItem, text: entry.Text})
	case domain.UserComments:
		transcript.items = append(transcript.items, item{kind: commentsItem, comments: entry.Comments, text: entry.Text})
	case domain.AgentReply:
		if entry.ParentToolUseID == "" {
			transcript.items = append(transcript.items, item{kind: replyItem, text: entry.Text})
		}
	case domain.ToolCalled:
		transcript.addCall(entry)
	case domain.ToolFinished:
		if call, known := transcript.calls[entry.ToolUseID]; known {
			call.finished = &entry
			transcript.invalidate(call)
		}
	case domain.TurnRecorded:
		if entry.Turn.Status == domain.TurnFailed {
			transcript.stopOpenCalls()
		}
		transcript.items = append(transcript.items, item{kind: turnItem, turn: entry.Turn})
	}
}

// addCall puts a call into the group the transcript ends with, or a new
// one; a subagent's call goes to the call that started the subagent and
// is dropped when that call is unknown.
func (transcript *transcript) addCall(called domain.ToolCalled) {
	if transcript.calls == nil {
		transcript.calls = map[string]*toolCall{}
	}
	call := &toolCall{called: called}
	if called.ParentToolUseID != "" {
		parent, known := transcript.calls[called.ParentToolUseID]
		if !known {
			return
		}
		call.itemIndex = parent.itemIndex
		parent.subagentCalls = append(parent.subagentCalls, call)
	} else {
		last := len(transcript.items) - 1
		if last < 0 || transcript.items[last].kind != groupItem {
			transcript.items = append(transcript.items, item{kind: groupItem, group: &toolGroup{}})
			last++
		}
		call.itemIndex = last
		group := transcript.items[last].group
		group.calls = append(group.calls, call)
	}
	transcript.calls[called.ID] = call
	transcript.invalidate(call)
}

func (transcript *transcript) invalidate(call *toolCall) {
	transcript.items[call.itemIndex].renderedWidth = 0
}

// stopOpenCalls marks calls without a result as interrupted: their turn
// ended, or the agent that ran them is gone.
func (transcript *transcript) stopOpenCalls() {
	for _, call := range transcript.calls {
		if call.finished == nil && !call.stopped {
			call.stopped = true
			transcript.invalidate(call)
		}
	}
}

// running tells whether a call still runs somewhere, so the spinner must turn.
func (transcript *transcript) running() bool {
	for _, call := range transcript.calls {
		if call.status() == callRunning {
			return true
		}
	}
	return false
}

func (transcript *transcript) warn(text string) {
	transcript.items = append(transcript.items, item{kind: warningItem, text: text})
}

// render reuses cached items, except groups with running calls, which
// show the spinner's current frame. The group at markedItem is the one the
// Tools tab shows. itemStarts holds each item's first line, then the line
// count.
func (transcript *transcript) render(width int, spinnerFrame string, markedItem int) (string, []int) {
	blocks := make([]string, 0, len(transcript.items))
	itemStarts := make([]int, 0, len(transcript.items)+1)
	line := 0
	for index := range transcript.items {
		cached := &transcript.items[index]
		animated := cached.kind == groupItem && cached.group.running()
		marked := index == markedItem
		if cached.renderedWidth != width || width <= 0 || animated || cached.renderedMarked != marked {
			cached.rendered = transcript.renderItem(*cached, width, spinnerFrame, marked)
			cached.renderedWidth = width
			cached.renderedMarked = marked
		}
		blocks = append(blocks, cached.rendered)
		itemStarts = append(itemStarts, line)
		line += strings.Count(cached.rendered, "\n") + 1
	}
	return strings.Join(blocks, "\n"), append(itemStarts, line)
}

func (transcript *transcript) renderItem(item item, width int, spinnerFrame string, marked bool) string {
	wrap := lipgloss.NewStyle().Width(max(width, 20))
	switch item.kind {
	case userItem:
		return "\n" + userStyle.Render("› ") + wrap.Width(max(width-2, 18)).Render(item.text)
	case commentsItem:
		cards := make([]string, 0, len(item.comments)+1)
		for _, comment := range item.comments {
			cards = append(cards, renderCommentCard(comment, width))
		}
		if strings.TrimSpace(item.text) != "" {
			cards = append(cards, userStyle.Render("› ")+wrap.Width(max(width-2, 18)).Render(item.text))
		}
		return "\n" + strings.Join(cards, "\n")
	case replyItem:
		return renderMarkdown(item.text, width)
	case groupItem:
		return renderGroup(item.group, width, spinnerFrame, marked)
	case turnItem:
		return renderTurnSeparator(item.turn, width)
	case warningItem:
		return warningStyle.Render(wrap.Render("! " + item.text))
	}
	return ""
}

func renderTurnSeparator(turn domain.Turn, width int) string {
	style := dimStyle
	label := fmt.Sprintf(" turn %d · %s", turn.Index, turn.Duration.Round(100*time.Millisecond))
	if stats := turn.Stats; stats != nil && stats.FilesChanged > 0 {
		label += fmt.Sprintf(" · %d %s +%d −%d", stats.FilesChanged, plural(stats.FilesChanged, "file", "files"), stats.LinesAdded, stats.LinesRemoved)
	}
	switch {
	case turn.CostUSD >= 0.01:
		label += fmt.Sprintf(" · $%.2f", turn.CostUSD)
	case turn.CostUSD > 0:
		label += " · <$0.01"
	}
	label += " "
	if turn.Status == domain.TurnFailed {
		style = errorStyle
		label = fmt.Sprintf(" turn %d stopped ", turn.Index)
	}
	fill := max(width-lipgloss.Width(label)-2, 0)
	return style.Render("──" + label + strings.Repeat("─", fill))
}

func renderCommentCard(comment domain.ReviewComment, width int) string {
	newLines, removedLines := comment.LineRanges()
	location := comment.Repo + "/" + comment.Path
	if newLines != "" {
		location += ":" + newLines
	} else if removedLines != "" {
		location += ":-" + removedLines
	}
	if comment.Turn > 0 {
		location += dimStyle.Render(fmt.Sprintf(" (turn %d)", comment.Turn))
	}
	innerWidth := max(width-4, 16)
	lines := []string{cardTitleStyle.Render(location)}
	for _, line := range comment.Excerpt {
		lines = append(lines, renderDiffLine(line, innerWidth))
	}
	lines = append(lines, "", lipgloss.NewStyle().Width(innerWidth).Render(comment.Body))
	return cardStyle.Width(width).Render(strings.Join(lines, "\n"))
}

func renderDiffLine(line domain.DiffLine, width int) string {
	switch line.Kind {
	case domain.LineAdded:
		return addedStyle.Render(truncate(fmt.Sprintf("+%4d %s", line.NewNo, line.Text), width))
	case domain.LineRemoved:
		return removedStyle.Render(truncate(fmt.Sprintf("-%4d %s", line.OldNo, line.Text), width))
	}
	return dimStyle.Render(truncate(fmt.Sprintf(" %4d %s", line.NewNo, line.Text), width))
}

// truncate cuts text to width cells, marking the cut.
func truncate(text string, width int) string {
	if width <= 1 || lipgloss.Width(text) <= width {
		return text
	}
	runes := []rune(text)
	for len(runes) > 0 && lipgloss.Width(string(runes))+1 > width {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "…"
}

func splitLines(value any) []string {
	text, _ := value.(string)
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}
