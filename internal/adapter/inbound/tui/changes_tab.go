package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// diffGutterWidth is the cursor/selection cell and the comment marker cell
// in front of each diff row.
const diffGutterWidth = 2

// changesScope picks the Changes tab's diff: the whole branch, one turn,
// or the changes after a turn, before the next (between).
type changesScope struct {
	branch bool
	// latest shows the newest turn, also after another one is recorded.
	latest  bool
	turn    int
	between bool
}

// diffKey names one load of a scope's diff. A turn's diff never changes;
// the branch's and a subagent's do, so their loads are told apart by
// generation.
type diffKey struct {
	turn       int
	between    bool
	generation int
	// agent is the subagent whose own edits the tab shows.
	agent string
}

// diffStop is a diff the tab steps through: a turn's, or the changes
// between it and the next.
type diffStop struct {
	turn    int
	between bool
}

type loadedDiff struct {
	pending bool
	diffs   []domain.RenderedDiff
	err     error
}

type diffLoadedMsg struct {
	key   diffKey
	diffs []domain.RenderedDiff
	err   error
}

// changesState is the Changes tab's state; files are selected by repo and
// path, so the selection survives reloads.
type changesState struct {
	scope            changesScope
	branchGeneration int
	// branchStale defers a reload of the branch while lines are selected.
	branchStale  bool
	selectedRepo string
	selectedPath string
	// selectedIndex tells apart rows of the same file, as a subagent's
	// edits of one file each have a row.
	selectedIndex int
	listOffset    int
	// linesFocused sends j/k to the diff's cursor instead of the file list.
	linesFocused bool
	cursor       int
	diffOffset   int
	// cursorFor is the file and scope the cursor belongs to; another one
	// starts at its first change.
	cursorFor string
	review    reviewState
}

// changeRow is a line of the file list: a repo, or a file of it.
type changeRow struct {
	repo      string
	diffIndex int
	// fileIndex is -1 for the repo's own row.
	fileIndex int
}

// shownTurn is the turn index the scope shows, 0 for the branch or when
// there are no turns yet.
func (chatModel model) shownTurn() int {
	scope := chatModel.diffPane.scope
	if scope.branch || chatModel.agent != "" {
		return 0
	}
	if scope.latest {
		if turns := chatModel.chat.Turns(); len(turns) > 0 {
			return turns[len(turns)-1].Index
		}
		return 0
	}
	return scope.turn
}

// showsBetween tells whether the tab shows the changes after shownTurn,
// before the next turn.
func (chatModel model) showsBetween() bool {
	scope := chatModel.diffPane.scope
	return scope.between && !scope.branch && !scope.latest && chatModel.agent == ""
}

func (chatModel model) shownScope() port.DiffScope {
	return port.DiffScope{Turn: chatModel.shownTurn(), BetweenTurns: chatModel.showsBetween()}
}

// diffStops lists the turns and the changes between them in log order.
func (chatModel model) diffStops() []diffStop {
	var stops []diffStop
	for _, turn := range chatModel.chat.Turns() {
		stops = append(stops, diffStop{turn: turn.Index})
	}
	for _, between := range chatModel.chat.BetweenTurns() {
		stops = append(stops, diffStop{turn: between.AfterTurn, between: true})
	}
	slices.SortStableFunc(stops, func(first, second diffStop) int {
		if first.turn != second.turn {
			return first.turn - second.turn
		}
		if first.between == second.between {
			return 0
		}
		if second.between {
			return -1
		}
		return 1
	})
	return stops
}

// diffKey is the load the tab shows; false when there is nothing to load,
// and emptyReason then says why.
func (chatModel model) diffKey() (diffKey, bool) {
	if chatModel.agent != "" {
		return diffKey{agent: chatModel.agent, generation: chatModel.agentChangeCount(chatModel.agent)}, true
	}
	if chatModel.diffPane.scope.branch {
		return diffKey{generation: chatModel.diffPane.branchGeneration}, true
	}
	turnIndex := chatModel.shownTurn()
	if turnIndex == 0 || chatModel.emptyReason() != "" {
		return diffKey{}, false
	}
	return diffKey{turn: turnIndex, between: chatModel.showsBetween()}, true
}

// emptyReason explains a turn scope that has no diff to load.
func (chatModel model) emptyReason() string {
	if chatModel.diffPane.scope.branch || chatModel.agent != "" {
		return ""
	}
	turnIndex := chatModel.shownTurn()
	if turnIndex == 0 {
		return "No turns yet. t shows the branch."
	}
	if chatModel.showsBetween() {
		betweens := chatModel.chat.BetweenTurns()
		position := slices.IndexFunc(betweens, func(between domain.ChangesBetweenTurns) bool { return between.AfterTurn == turnIndex })
		switch {
		case position < 0:
			return fmt.Sprintf("The changes after turn %d are unknown.", turnIndex)
		case !overlap(betweens[position].From, betweens[position].To):
			return fmt.Sprintf("The changes after turn %d have no snapshots.", turnIndex)
		}
		return ""
	}
	turns := chatModel.chat.Turns()
	position := slices.IndexFunc(turns, func(turn domain.Turn) bool { return turn.Index == turnIndex })
	if position < 0 {
		return fmt.Sprintf("Turn %d is unknown.", turnIndex)
	}
	if !overlap(turns[position].Before, turns[position].After) {
		return fmt.Sprintf("Turn %d has no snapshots: its changes are unknown.", turnIndex)
	}
	return ""
}

// overlap tells whether some repo has snapshots on both sides.
func overlap(before, after domain.SnapshotSet) bool {
	for repo := range after {
		if _, recorded := before[repo]; recorded {
			return true
		}
	}
	return false
}

func (chatModel model) shownDiff() *loadedDiff {
	key, known := chatModel.diffKey()
	if !known {
		return nil
	}
	return chatModel.diffs[key]
}

// requestDiff loads the shown scope's diff once, while the tab is on screen.
func (chatModel *model) requestDiff() tea.Cmd {
	if !chatModel.pane.open || chatModel.pane.tab != changesTab {
		return nil
	}
	key, known := chatModel.diffKey()
	if !known {
		return nil
	}
	if _, requested := chatModel.diffs[key]; requested {
		return nil
	}
	if key.agent != "" {
		chatModel.diffs[key] = &loadedDiff{diffs: chatModel.agentDiffs(key.agent)}
		return nil
	}
	chatModel.diffs[key] = &loadedDiff{pending: true}
	return renderDiffCmd(chatModel.ctx, chatModel.chat, key)
}

func renderDiffCmd(ctx context.Context, chat port.ChatSession, key diffKey) tea.Cmd {
	return func() tea.Msg {
		diffs, err := chat.RenderDiff(ctx, port.DiffScope{Turn: key.turn, BetweenTurns: key.between}, port.DiffTarget{})
		return diffLoadedMsg{key: key, diffs: diffs, err: err}
	}
}

// reloadDiff drops the shown scope's diff, so it is loaded again.
func (chatModel *model) reloadDiff() {
	if chatModel.diffPane.scope.branch {
		chatModel.advanceBranch()
		return
	}
	if key, known := chatModel.diffKey(); known {
		delete(chatModel.diffs, key)
	}
}

func (chatModel *model) advanceBranch() {
	delete(chatModel.diffs, diffKey{generation: chatModel.diffPane.branchGeneration})
	chatModel.diffPane.branchGeneration++
	chatModel.diffPane.branchStale = false
}

// turnRecorded keeps the tab current: the branch is reloaded and a tab
// following the latest turn moves on to it. It stays where it is while
// lines are selected, and when the new turn changed nothing, e.g. one
// answering a comment, so the commented diff stays in view.
func (chatModel *model) turnRecorded(turn domain.Turn) {
	state := &chatModel.diffPane
	unchanged := turn.Stats != nil && turn.Stats.FilesChanged == 0
	if state.scope.latest && !state.scope.branch && (state.review.active() || unchanged) {
		if turns := chatModel.chat.Turns(); len(turns) > 1 && turns[len(turns)-1].Index == turn.Index {
			state.scope.latest = false
			state.scope.turn = turns[len(turns)-2].Index
		}
	}
	if state.review.active() && state.scope.branch {
		state.branchStale = true
		return
	}
	chatModel.advanceBranch()
}

func (chatModel *model) toggleScope() {
	scope := &chatModel.diffPane.scope
	scope.branch = !scope.branch
	if !scope.branch && !scope.latest && scope.turn == 0 {
		scope.latest = true
	}
}

// stepTurn moves to an earlier (delta < 0) or later turn, or the changes
// between turns; from the branch it goes to the latest turn.
func (chatModel *model) stepTurn(delta int) {
	turns := chatModel.chat.Turns()
	if len(turns) == 0 {
		return
	}
	stops := chatModel.diffStops()
	latestTurn := turns[len(turns)-1].Index
	scope := &chatModel.diffPane.scope
	position := slices.Index(stops, diffStop{turn: latestTurn})
	if !scope.branch {
		current := diffStop{turn: chatModel.shownTurn(), between: chatModel.showsBetween()}
		if found := slices.Index(stops, current); found >= 0 {
			position = max(min(found+delta, len(stops)-1), 0)
		}
	}
	stop := stops[position]
	scope.branch = false
	scope.turn, scope.between = stop.turn, stop.between
	scope.latest = !stop.between && stop.turn == latestTurn
}

func (chatModel model) scopeLabel() string {
	if chatModel.agent != "" {
		return "own edits"
	}
	if chatModel.diffPane.scope.branch {
		return "branch"
	}
	turnIndex := chatModel.shownTurn()
	if turnIndex == 0 {
		return "no turns"
	}
	if chatModel.showsBetween() {
		return fmt.Sprintf("between turns %d and %d", turnIndex, turnIndex+1)
	}
	turns := chatModel.chat.Turns()
	return fmt.Sprintf("turn %d of %d", turnIndex, turns[len(turns)-1].Index)
}

func changeRows(diffs []domain.RenderedDiff) []changeRow {
	var rows []changeRow
	for diffIndex, diff := range diffs {
		if len(diff.Files) == 0 {
			continue
		}
		rows = append(rows, changeRow{repo: diff.Files[0].Repo, diffIndex: diffIndex, fileIndex: -1})
		for fileIndex, file := range diff.Files {
			rows = append(rows, changeRow{repo: file.Repo, diffIndex: diffIndex, fileIndex: fileIndex})
		}
	}
	return rows
}

// selectedRow is the selected file's row, the first file's when the
// selected one is gone; -1 without files.
func (state changesState) selectedRow(loaded *loadedDiff, rows []changeRow) int {
	first, firstMatch := -1, -1
	for index, row := range rows {
		if row.fileIndex < 0 {
			continue
		}
		if first < 0 {
			first = index
		}
		file := loaded.diffs[row.diffIndex].Files[row.fileIndex]
		if file.Repo == state.selectedRepo && file.Path() == state.selectedPath {
			if index == state.selectedIndex {
				return index
			}
			if firstMatch < 0 {
				firstMatch = index
			}
		}
	}
	if firstMatch >= 0 {
		return firstMatch
	}
	return first
}

func (state *changesState) selectRow(loaded *loadedDiff, rows []changeRow, index int) {
	file := loaded.diffs[rows[index].diffIndex].Files[rows[index].fileIndex]
	state.selectedRepo, state.selectedPath, state.selectedIndex = file.Repo, file.Path(), index
}

// selectedFile is the file whose diff the tab shows.
func (chatModel model) selectedFile() (domain.RenderedDiff, int, bool) {
	loaded := chatModel.shownDiff()
	if loaded == nil || loaded.pending || loaded.err != nil {
		return domain.RenderedDiff{}, 0, false
	}
	rows := changeRows(loaded.diffs)
	index := chatModel.diffPane.selectedRow(loaded, rows)
	if index < 0 {
		return domain.RenderedDiff{}, 0, false
	}
	return loaded.diffs[rows[index].diffIndex], rows[index].fileIndex, true
}

// fileRows are the diff rows shown for a file: its hunks, or its header
// when it has none, e.g. a binary file.
func fileRows(diff domain.RenderedDiff, fileIndex int) []domain.DiffRow {
	showHeader := len(diff.Files[fileIndex].Hunks) == 0
	var rows []domain.DiffRow
	for _, row := range diff.Rows {
		if row.File == fileIndex && (row.Kind != domain.RowFileHeader || showHeader) {
			rows = append(rows, row)
		}
	}
	return rows
}

func (chatModel model) shownRows() []domain.DiffRow {
	diff, fileIndex, known := chatModel.selectedFile()
	if !known {
		return nil
	}
	return fileRows(diff, fileIndex)
}

// diffRowsHeight is how many diff rows fit below the fallback note, next
// to the comment editor when one is open.
func (chatModel model) diffRowsHeight() int {
	loaded := chatModel.shownDiff()
	if loaded == nil || loaded.pending {
		return 1
	}
	_, diffHeight := paneHeights(chatModel.bodyHeight(), len(changeRows(loaded.diffs)))
	if diff, _, known := chatModel.selectedFile(); known && diff.Fallback != "" {
		diffHeight--
	}
	if chatModel.diffPane.review.composing {
		diffHeight -= commentEditorHeight
	}
	return max(diffHeight, 1)
}

// syncChanges keeps the selected file and the cursor in view; another
// file starts with the cursor on its first change.
func (chatModel *model) syncChanges() {
	state := &chatModel.diffPane
	loaded := chatModel.shownDiff()
	if loaded == nil || loaded.pending || loaded.err != nil {
		return
	}
	rows := changeRows(loaded.diffs)
	index := state.selectedRow(loaded, rows)
	if index < 0 {
		return
	}
	file := loaded.diffs[rows[index].diffIndex].Files[rows[index].fileIndex]
	state.selectRow(loaded, rows, index)

	listHeight, _ := paneHeights(chatModel.bodyHeight(), len(rows))
	top := index
	if top > 0 && rows[top-1].fileIndex < 0 {
		top--
	}
	offset := min(state.listOffset, top)
	offset = max(offset, index-listHeight+1)
	state.listOffset = max(min(offset, len(rows)-listHeight), 0)

	diffRows := chatModel.shownRows()
	cursorFor := fmt.Sprintf("%s/%s@%d/%v", file.Repo, file.Path(), chatModel.shownTurn(), chatModel.showsBetween())
	if chatModel.agent != "" {
		cursorFor += fmt.Sprintf("@%s#%d", chatModel.agent, index)
	}
	if state.cursorFor != cursorFor {
		state.cursorFor, state.cursor, state.diffOffset = cursorFor, firstChange(diffRows, file), 0
		state.review = reviewState{}
	}
	state.cursor = max(min(state.cursor, len(diffRows)-1), 0)
	rowsHeight := chatModel.diffRowsHeight()
	diffOffset := state.diffOffset
	if state.linesFocused {
		diffOffset = min(diffOffset, state.cursor)
		diffOffset = max(diffOffset, state.cursor-rowsHeight+1)
	}
	diffOffset = state.keepCommentInView(diffOffset, rowsHeight)
	state.diffOffset = max(min(diffOffset, len(diffRows)-rowsHeight), 0)
}

func firstChange(rows []domain.DiffRow, file domain.FileDiff) int {
	for index, row := range rows {
		if row.Kind == domain.RowLine && file.Hunks[row.Hunk].Lines[row.Line].Kind != domain.LineContext {
			return index
		}
	}
	return 0
}

func (chatModel *model) stepFile(delta int) {
	loaded := chatModel.shownDiff()
	if loaded == nil || loaded.pending || loaded.err != nil {
		return
	}
	rows := changeRows(loaded.diffs)
	index := chatModel.diffPane.selectedRow(loaded, rows)
	if index < 0 {
		return
	}
	for next := index + delta; next >= 0 && next < len(rows); next += delta {
		if rows[next].fileIndex >= 0 {
			chatModel.diffPane.selectRow(loaded, rows, next)
			return
		}
	}
}

func (chatModel *model) scrollDiff(delta int) {
	state := &chatModel.diffPane
	rowCount := len(chatModel.shownRows())
	rowsHeight := chatModel.diffRowsHeight()
	// The open editor's comment is fixed: moving the cursor would only move
	// the highlighted selection away from it.
	if state.linesFocused && !state.review.composing {
		state.cursor = max(min(state.cursor+delta, rowCount-1), 0)
	}
	offset := state.keepCommentInView(state.diffOffset+delta, rowsHeight)
	state.diffOffset = max(min(offset, rowCount-rowsHeight), 0)
}

// handleChangesKey takes the Changes tab's keys; false leaves the key to
// the pane.
func (chatModel *model) handleChangesKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	state := &chatModel.diffPane
	if state.review.composing {
		return chatModel.handleCommentKey(msg), true
	}
	if chatModel.agent != "" && slices.Contains([]string{"t", "[", "]", "D", "S"}, msg.String()) {
		chatModel.notice = "a subagent's edits have no turns or snapshots: see the main tab"
		return nil, true
	}
	switch keystroke := msg.String(); keystroke {
	case "esc":
		switch {
		case state.review.selecting:
			chatModel.endSelection()
		case state.linesFocused:
			state.linesFocused = false
		default:
			return nil, false
		}
	case "j", "down":
		if state.linesFocused {
			state.cursor = min(state.cursor+1, len(chatModel.shownRows())-1)
		} else {
			chatModel.stepFile(1)
		}
	case "k", "up":
		if state.linesFocused {
			state.cursor = max(state.cursor-1, 0)
		} else {
			chatModel.stepFile(-1)
		}
	case "enter", "l", "right":
		if len(chatModel.shownRows()) > 0 {
			state.linesFocused = true
		}
	case "h", "left":
		if !state.review.selecting {
			state.linesFocused = false
		}
	case "g", "home":
		state.cursor, state.diffOffset = 0, 0
	case "G", "end":
		state.cursor = len(chatModel.shownRows()) - 1
		state.diffOffset = len(chatModel.shownRows())
	case "pgdown":
		chatModel.scrollDiff(chatModel.diffRowsHeight() - 1)
	case "pgup":
		chatModel.scrollDiff(1 - chatModel.diffRowsHeight())
	case "t", "[", "]":
		if state.review.active() {
			chatModel.notice = "finish or cancel the selection first"
			return nil, true
		}
		switch keystroke {
		case "t":
			chatModel.toggleScope()
		case "[":
			chatModel.stepTurn(-1)
		case "]":
			chatModel.stepTurn(1)
		}
		if state.branchStale {
			chatModel.advanceBranch()
		}
	case "r":
		if !state.review.active() {
			chatModel.reloadDiff()
		}
	case "v":
		chatModel.toggleSelection()
	case "c":
		return chatModel.startComment(), true
	case "D", "S":
		return chatModel.openHostView(keystroke == "S"), true
	default:
		return nil, false
	}
	return nil, true
}

func (chatModel model) changesKeys() []string {
	review := chatModel.diffPane.review
	switch {
	case review.composing:
		if chatModel.inserting {
			return []string{"esc normal", "enter newline"}
		}
		return []string{"i insert", "enter send", "esc cancel"}
	case review.selecting:
		return []string{"j/k extend", "c comment", "esc cancel"}
	case chatModel.agent != "" && chatModel.diffPane.linesFocused:
		return []string{"j/k line", "v select", "c comment", "pgup/pgdown scroll", "esc files"}
	case chatModel.agent != "":
		return []string{"j/k file", "enter lines", "tab tools", "esc close"}
	case chatModel.diffPane.linesFocused:
		return []string{"j/k line", "v select", "c comment", "pgup/pgdown scroll", "D host view", "S side by side", "esc files"}
	}
	return []string{"j/k file", "enter lines", "t turn/branch", "[/] turn", "D host view", "S side by side", "r reload", "tab tools", "esc close"}
}

// changesLines is the tab below its tab bar, height lines of width cells.
func (chatModel model) changesLines(width, height int) []string {
	if reason := chatModel.emptyReason(); reason != "" {
		return []string{dimStyle.Render(truncate(reason, width))}
	}
	loaded := chatModel.shownDiff()
	switch {
	case loaded == nil || loaded.pending:
		return []string{dimStyle.Render("loading…")}
	case loaded.err != nil:
		return styledBlock("diff: "+loaded.err.Error(), width, errorStyle)
	case len(loaded.diffs) == 0:
		message := "No changes on the branch."
		switch turnIndex := chatModel.shownTurn(); {
		case chatModel.agent != "":
			message = "The agent changed no files so far."
		case chatModel.showsBetween():
			message = fmt.Sprintf("Nothing changed between turns %d and %d.", turnIndex, turnIndex+1)
		case turnIndex > 0:
			message = fmt.Sprintf("Turn %d changed no files.", turnIndex)
		}
		return []string{dimStyle.Render(message)}
	}
	state := chatModel.diffPane
	rows := changeRows(loaded.diffs)
	selected := state.selectedRow(loaded, rows)
	listHeight, _ := paneHeights(height+1, len(rows))
	var lines []string
	for index := state.listOffset; index < min(state.listOffset+listHeight, len(rows)); index++ {
		lines = append(lines, renderChangeRow(loaded.diffs[rows[index].diffIndex], rows[index], width, index == selected))
	}
	for len(lines) < listHeight {
		lines = append(lines, "")
	}
	lines = append(lines, dimStyle.Render(strings.Repeat("─", width)))
	return append(lines, chatModel.diffLines(width)...)
}

func (chatModel model) diffLines(width int) []string {
	diff, fileIndex, known := chatModel.selectedFile()
	if !known {
		return nil
	}
	var lines []string
	if diff.Fallback != "" {
		lines = append(lines, dimStyle.Render(truncate("plain colours: "+diff.Fallback, width)))
	}
	state := chatModel.diffPane
	rows := fileRows(diff, fileIndex)
	file := diff.Files[fileIndex]
	from, to := state.review.rangeOf(state.cursor)
	rowsHeight := chatModel.diffRowsHeight()
	for index := state.diffOffset; index < min(state.diffOffset+rowsHeight, len(rows)); index++ {
		row := rows[index]
		gutter := " "
		switch {
		case state.review.selecting && index >= from && index <= to:
			gutter = warningStyle.Render("┃")
		case state.linesFocused && index == state.cursor:
			gutter = lipgloss.NewStyle().Bold(true).Render("›")
		}
		marker := " "
		if row.Kind == domain.RowLine && chatModel.commented[markOf(file.Repo, file.Path(), file.Hunks[row.Hunk].Lines[row.Line])] {
			marker = cardTitleStyle.Render("●")
		}
		text := row.Colored
		if text == "" {
			text = row.Plain
		}
		lines = append(lines, gutter+marker+fitLine(text, max(width-diffGutterWidth, 1)))
		if state.review.composing && index == to {
			lines = append(lines, chatModel.commentEditorLines(width)...)
		}
	}
	return lines
}

func renderChangeRow(diff domain.RenderedDiff, row changeRow, width int, selected bool) string {
	if row.fileIndex < 0 {
		stats := domain.StatsOf(diff.Files)
		stat := fmt.Sprintf("%d %s +%d −%d", stats.FilesChanged, plural(stats.FilesChanged, "file", "files"), stats.LinesAdded, stats.LinesRemoved)
		if row.repo == commandsGroup {
			stat = fmt.Sprintf("%d %s", stats.FilesChanged, plural(stats.FilesChanged, "command", "commands"))
		}
		label := truncate(row.repo, max(width-lipgloss.Width(stat)-1, 4))
		gap := max(width-lipgloss.Width(label)-lipgloss.Width(stat), 1)
		return lipgloss.NewStyle().Bold(true).Render(label) + strings.Repeat(" ", gap) + dimStyle.Render(stat)
	}
	file := diff.Files[row.fileIndex]
	stats := domain.StatsOf([]domain.FileDiff{file})
	stat := fmt.Sprintf("+%d −%d", stats.LinesAdded, stats.LinesRemoved)
	if file.Binary {
		stat = "binary"
	}
	if len(file.Hunks) == 1 && file.Hunks[0].Section == locationUnknown {
		stat += " ?"
	}
	letter, letterStyle := "M", toolStyle
	switch {
	case file.Repo == commandsGroup:
		letter, letterStyle, stat = "$", warningStyle, ""
	case file.Status == domain.FileAdded:
		letter, letterStyle = "A", addedStyle
	case file.Status == domain.FileDeleted:
		letter, letterStyle = "D", removedStyle
	}
	indent := "  "
	label := truncate(file.Path(), max(width-len(indent)-2-lipgloss.Width(stat)-1, 4))
	gap := max(width-len(indent)-2-lipgloss.Width(label)-lipgloss.Width(stat), 1)
	if selected {
		return selectedStyle.Render(indent + letter + " " + label + strings.Repeat(" ", gap) + stat)
	}
	return indent + letterStyle.Render(letter) + " " + label + strings.Repeat(" ", gap) + dimStyle.Render(stat)
}
