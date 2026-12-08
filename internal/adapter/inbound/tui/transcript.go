package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

type itemKind int

const (
	userItem itemKind = iota
	commentsItem
	replyItem
	groupItem
	turnItem
	warningItem
	// agentHeaderItem opens a subagent's view: what it is, how it runs, and
	// its report once done.
	agentHeaderItem
)

type item struct {
	kind     itemKind
	text     string
	comments []domain.ReviewComment
	group    *toolGroup
	turn     domain.Turn
	// agent is the subagent call an agentHeaderItem describes.
	agent *toolCall

	// rendered caches the item at renderedWidth; zero width means stale.
	// Copies of the model share it through the items slice, which is safe
	// because it only ever holds what renderItem returns for the item.
	rendered       string
	renderedWidth  int
	renderedMarked bool
	// renderedState is what an agent header showed, so it is drawn again
	// only when that changes.
	renderedState string
}

// transcript is the chat as shown: entries from the log and warnings, with
// tool calls folded into groups and subagent calls into the call that
// started them. Each subagent has a view of its own, holding its replies
// and calls.
type transcript struct {
	// items is the main agent's view.
	items []item
	// agentItems holds each subagent's view by the call that started it;
	// agentOrder lists those calls as they came.
	agentItems map[string][]item
	agentOrder []string
	// calls finds a call's group by its id, for results and subagent calls.
	calls map[string]*toolCall
	// tasks holds each task's last state by its id; taskOfCall finds a
	// task by the call that started it, which a resumed run may change.
	tasks      map[string]*domain.Task
	taskOfCall map[string]string
	// agentIDs holds the agent's own ID for each subagent, by the call that
	// started it.
	agentIDs map[string]string
	// worktrees holds where subagents with a worktree of their own work.
	worktrees *domain.SubagentWorktrees
	// rootDir is cut from paths, which tools report absolute.
	rootDir string
}

func (transcript *transcript) add(entry domain.ChatEntry) {
	if transcript.worktrees == nil {
		transcript.worktrees = domain.NewSubagentWorktrees(nil)
	}
	transcript.worktrees.Add(entry)
	switch entry := entry.(type) {
	case domain.UserText:
		transcript.items = append(transcript.items, item{kind: userItem, text: entry.Text})
	case domain.UserComments:
		transcript.items = append(transcript.items, item{kind: commentsItem, comments: entry.Comments, text: entry.Text})
	case domain.AgentReply:
		if entry.ParentToolUseID == "" {
			transcript.items = append(transcript.items, item{kind: replyItem, text: entry.Text})
		} else if _, known := transcript.agentItems[entry.ParentToolUseID]; known {
			transcript.agentItems[entry.ParentToolUseID] = append(transcript.agentItems[entry.ParentToolUseID], item{kind: replyItem, text: entry.Text})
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
	case domain.TaskUpdated:
		transcript.updateTask(entry.Task)
	case domain.SubagentIdentified:
		if transcript.agentIDs == nil {
			transcript.agentIDs = map[string]string{}
		}
		transcript.agentIDs[entry.ToolUseID] = entry.AgentID
	}
}

// answerTo is the agent's last reply after comment was sent, before the
// next message; "" while there is none.
func (transcript transcript) answerTo(comment domain.ReviewComment) string {
	sameComment := func(sent domain.ReviewComment) bool {
		return sent.Repo == comment.Repo && sent.Path == comment.Path && sent.Body == comment.Body && sent.Commits == comment.Commits
	}
	for index := len(transcript.items) - 1; index >= 0; index-- {
		if transcript.items[index].kind != commentsItem || !slices.ContainsFunc(transcript.items[index].comments, sameComment) {
			continue
		}
		answer := ""
		for _, later := range transcript.items[index+1:] {
			switch later.kind {
			case replyItem:
				answer = later.text
			case userItem, commentsItem:
				return answer
			}
		}
		return answer
	}
	return ""
}

func (transcript *transcript) updateTask(task domain.Task) {
	if transcript.tasks == nil {
		transcript.tasks, transcript.taskOfCall = map[string]*domain.Task{}, map[string]string{}
	}
	transcript.tasks[task.ID] = &task
	if task.ToolUseID != "" {
		transcript.taskOfCall[task.ToolUseID] = task.ID
	}
	for callID, taskID := range transcript.taskOfCall {
		if call, known := transcript.calls[callID]; known && taskID == task.ID {
			call.task = &task
			transcript.invalidate(call)
		}
	}
}

func (transcript *transcript) taskStartedBy(callID string) *domain.Task {
	taskID, known := transcript.taskOfCall[callID]
	if !known {
		return nil
	}
	return transcript.tasks[taskID]
}

// addCall puts a call into the group its view ends with, or a new one; a
// subagent's call also folds into the call that started the subagent, in
// every view that shows that call, and is dropped when that call is unknown.
func (transcript *transcript) addCall(called domain.ToolCalled) {
	if transcript.calls == nil {
		transcript.calls = map[string]*toolCall{}
	}
	call := &toolCall{called: called, task: transcript.taskStartedBy(called.ID)}
	if called.ParentToolUseID != "" {
		parent, known := transcript.calls[called.ParentToolUseID]
		if !known {
			return
		}
		call.itemIndex = parent.itemIndex
		call.agentItem = maps.Clone(parent.agentItem)
		if call.agentItem == nil {
			call.agentItem = map[string]int{}
		}
		parent.subagentCalls = append(parent.subagentCalls, call)
		view := transcript.agentItems[parent.called.ID]
		view, call.agentItem[parent.called.ID] = appendToGroup(view, call)
		transcript.agentItems[parent.called.ID] = view
	} else {
		transcript.items, call.itemIndex = appendToGroup(transcript.items, call)
	}
	transcript.calls[called.ID] = call
	if call.isSubagent() {
		transcript.openView(call)
	}
	transcript.invalidate(call)
}

// appendToGroup adds the call to the group the items end with, or a new one.
func appendToGroup(items []item, call *toolCall) ([]item, int) {
	last := len(items) - 1
	if last < 0 || items[last].kind != groupItem {
		items = append(items, item{kind: groupItem, group: &toolGroup{}})
		last++
	}
	group := items[last].group
	group.calls = append(group.calls, call)
	return items, last
}

// openView starts a subagent's view with its header and the prompt it got.
func (transcript *transcript) openView(call *toolCall) {
	if transcript.agentItems == nil {
		transcript.agentItems = map[string][]item{}
	}
	view := []item{{kind: agentHeaderItem, agent: call}}
	if prompt := call.subagentCall().Prompt; strings.TrimSpace(prompt) != "" {
		view = append(view, item{kind: userItem, text: prompt})
	}
	transcript.agentItems[call.called.ID] = view
	transcript.agentOrder = append(transcript.agentOrder, call.called.ID)
}

// viewItems is the view of the agent a call started, the main agent's for "".
func (transcript *transcript) viewItems(agentID string) []item {
	if agentID == "" {
		return transcript.items
	}
	return transcript.agentItems[agentID]
}

// itemIn is the item that shows the call in an agent's view, -1 for none.
func (call *toolCall) itemIn(agentID string) int {
	if agentID == "" {
		return call.itemIndex
	}
	if index, shown := call.agentItem[agentID]; shown {
		return index
	}
	return -1
}

func (transcript *transcript) invalidate(call *toolCall) {
	transcript.items[call.itemIndex].renderedWidth = 0
	for agentID, index := range call.agentItem {
		transcript.agentItems[agentID][index].renderedWidth = 0
	}
}

// stopOpenCalls marks calls without a result as interrupted when their
// turn ended; calls of a task that still runs go on.
func (transcript *transcript) stopOpenCalls() {
	for _, call := range transcript.calls {
		if call.finished == nil && !call.stopped && !transcript.inRunningTask(call) {
			call.stopped = true
			transcript.invalidate(call)
		}
	}
}

// stopAll ends every open call and running task: the agent that ran them
// is gone.
func (transcript *transcript) stopAll() {
	for _, task := range transcript.tasks {
		if task.Running() {
			stopped := *task
			stopped.Status = domain.TaskStopped
			transcript.updateTask(stopped)
		}
	}
	for _, call := range transcript.calls {
		if call.finished == nil && !call.stopped {
			call.stopped = true
			transcript.invalidate(call)
		}
	}
}

// inRunningTask tells whether the call, or a call it was made under,
// started a running task.
func (transcript *transcript) inRunningTask(call *toolCall) bool {
	visited := map[*toolCall]bool{}
	for current := call; current != nil && !visited[current]; current = transcript.calls[current.called.ParentToolUseID] {
		if current.taskRunning() {
			return true
		}
		visited[current] = true
	}
	return false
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

// spaced items stand apart: a blank line above and below.
func (kind itemKind) spaced() bool {
	switch kind {
	case userItem, commentsItem, groupItem, turnItem, agentHeaderItem:
		return true
	}
	return false
}

// endsSpaced tells whether text following the main view needs a blank line.
func (transcript *transcript) endsSpaced() bool {
	last := len(transcript.items) - 1
	return last >= 0 && transcript.items[last].kind.spaced()
}

// render draws an agent's view, the main agent's for "". It reuses cached
// items, except groups with running calls, which show the spinner's
// current frame. The group at markedItem is the one the Tools tab shows.
// itemStarts holds each item's first line, then the line count; a blank
// line between items counts to the one above it.
func (transcript *transcript) render(agentID string, width int, spinnerFrame string, markedItem int) (string, []int) {
	items := transcript.viewItems(agentID)
	blocks := make([]string, 0, len(items))
	itemStarts := make([]int, 0, len(items)+1)
	line := 0
	for index := range items {
		cached := &items[index]
		animated := cached.kind == groupItem && cached.group.running()
		marked := index == markedItem
		state := ""
		if cached.kind == agentHeaderItem {
			state = transcript.headerState(cached.agent, spinnerFrame)
		}
		if cached.renderedWidth != width || width <= 0 || animated || cached.renderedMarked != marked || cached.renderedState != state {
			cached.rendered = transcript.renderItem(*cached, width, spinnerFrame, marked)
			cached.renderedWidth = width
			cached.renderedMarked = marked
			cached.renderedState = state
		}
		if index > 0 && (cached.kind.spaced() || items[index-1].kind.spaced()) {
			blocks = append(blocks, "")
			line++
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
		return renderSentPrompt(item.text, width)
	case commentsItem:
		cards := make([]string, 0, len(item.comments)+1)
		for _, comment := range item.comments {
			cards = append(cards, renderCommentCard(comment, width))
		}
		if strings.TrimSpace(item.text) != "" {
			cards = append(cards, renderSentPrompt(item.text, width))
		}
		return strings.Join(cards, "\n")
	case replyItem:
		return renderMarkdown(item.text, width)
	case groupItem:
		return renderGroup(item.group, width, spinnerFrame, marked)
	case turnItem:
		return renderTurnSeparator(item.turn, width)
	case warningItem:
		return warningStyle.Render(wrap.Render("! " + item.text))
	case agentHeaderItem:
		return transcript.renderAgentHeader(item.agent, width, spinnerFrame)
	}
	return ""
}

func renderSentPrompt(text string, width int) string {
	return sentPromptStyle.Width(max(width, 20)).Render(text)
}

// renderPending shows messages the agent has not taken yet, dimmed, apart
// from the chat they join once taken.
func renderPending(pending []domain.PendingMessage, width int) string {
	lines := make([]string, 0, len(pending))
	for _, message := range pending {
		label := "queued"
		if message.Sent {
			label = "sent, not yet taken"
		}
		text := message.Text
		if message.Comments > 0 {
			text = strings.TrimSpace(fmt.Sprintf("%d %s %s", message.Comments, plural(message.Comments, "comment", "comments"), text))
		}
		lines = append(lines, dimStyle.Width(max(width, 20)).Render(fmt.Sprintf("┆ %s · %s", text, label)))
	}
	return strings.Join(lines, "\n")
}

func renderTurnSeparator(turn domain.Turn, width int) string {
	style := dimStyle
	label := fmt.Sprintf(" turn %d", turn.Index)
	if turn.ByAgent {
		label += " · started by agent"
	}
	label += " · " + turn.Duration.Round(100*time.Millisecond).String()
	label += statsLabel(turn.Stats)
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

func statsLabel(stats *domain.TurnStats) string {
	if stats == nil || stats.FilesChanged == 0 {
		return ""
	}
	return fmt.Sprintf(" · %d %s +%d −%d", stats.FilesChanged, plural(stats.FilesChanged, "file", "files"), stats.LinesAdded, stats.LinesRemoved)
}

func renderCommentCard(comment domain.ReviewComment, width int) string {
	newLines, removedLines := comment.LineRanges()
	location := comment.Repo + "/" + comment.Path
	if newLines != "" {
		location += ":" + newLines
	} else if removedLines != "" {
		location += ":-" + removedLines
	}
	switch commits := comment.Commits; {
	case comment.Turn > 0:
		location += dimStyle.Render(fmt.Sprintf(" (turn %d)", comment.Turn))
	case commits.Single:
		location += dimStyle.Render(" (commit " + shortSHA(commits.To) + ")")
	case commits.To != "":
		location += dimStyle.Render(" (" + shortSHA(commits.From) + ".." + shortSHA(commits.To) + ")")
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
