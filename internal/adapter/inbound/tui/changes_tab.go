package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// diffGutterWidth is the cursor/selection cell and the comment marker cell
// in front of each diff row.
const diffGutterWidth = 2

// changesScope picks the Changes tab's diff, see port.DiffScope. A turn
// scope with latest follows the newest turn, a running one included; turn
// keeps the turn it showed last.
type changesScope struct {
	kind      port.DiffScopeKind
	latest    bool
	turn      int
	toolUseID string
	agent     string
}

// latestTurnScope is where the tab starts: the newest turn.
func latestTurnScope() changesScope {
	return changesScope{kind: port.ScopeTurn, latest: true}
}

// diffKey names a load of the tab's diff.
type diffKey struct {
	scope port.DiffScope
	// agent is the subagent whose own edits the tab shows; generation
	// counts its calls, so new ones lay its edits out again.
	agent      string
	generation int
}

// loadedDiff keeps its diffs while it loads again, so a reload does not
// flicker. pending is a first load under way, loading a reload, and
// outdated asks for one.
type loadedDiff struct {
	pending  bool
	loading  bool
	outdated bool
	// live marks a diff that may still change: its scope ended at the
	// worktree when it was taken, or it is an agent's, which grows.
	live  bool
	diffs []domain.RenderedDiff
	err   error
}

type diffLoadedMsg struct {
	key   diffKey
	diffs []domain.RenderedDiff
	err   error
}

// liveTickMsg reloads a shown diff that ends at the worktree.
type liveTickMsg struct{}

// changesState is the Changes tab's state; files are selected by repo and
// path, so the selection survives reloads.
type changesState struct {
	scope changesScope
	// ticking is set while a liveTickMsg is on its way.
	ticking      bool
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
	// jump, when set, puts the cursor on its line once the diff is loaded.
	jump *threadJump
}

// changeRow is a line of the file list: a repo, or a file of it.
type changeRow struct {
	repo      string
	diffIndex int
	// fileIndex is -1 for the repo's own row.
	fileIndex int
}

// newestTurn is the running turn, else the last recorded one; 0 for none.
func (chatModel model) newestTurn() int {
	if running := chatModel.chat.RunningTurn(); running > 0 {
		return running
	}
	if turns := chatModel.chat.Turns(); len(turns) > 0 {
		return turns[len(turns)-1].Index
	}
	return 0
}

// turnStops are the turns [ and ] step through, the running one last.
func (chatModel model) turnStops() []int {
	var indices []int
	for _, turn := range chatModel.chat.Turns() {
		indices = append(indices, turn.Index)
	}
	if running := chatModel.chat.RunningTurn(); running > 0 && !slices.Contains(indices, running) {
		indices = append(indices, running)
	}
	return indices
}

// callStops are the calls [ and ] step through, in the order they started:
// those that changed files or run, a subagent's only while the Tools tab
// mixes them in.
func (chatModel model) callStops() []string {
	var stops []string
	for _, toolUseID := range chatModel.calls.order {
		if !chatModel.calls.changedFiles(toolUseID) {
			continue
		}
		if call, _ := chatModel.calls.snapshots.Call(toolUseID); call.Agent == "" || chatModel.pane.subagentCalls {
			stops = append(stops, toolUseID)
		}
	}
	return stops
}

// shownTurn is the turn index the scope shows, 0 for other scopes or when
// there are no turns yet.
func (chatModel model) shownTurn() int {
	scope := chatModel.diffPane.scope
	if scope.kind != port.ScopeTurn || chatModel.agent != "" {
		return 0
	}
	if scope.latest {
		return chatModel.newestTurn()
	}
	return scope.turn
}

// worktreeAgent tells whether the shown subagent works in a worktree of
// its own: its changes are there, not in the workspace's snapshots.
func (chatModel model) worktreeAgent() bool {
	if chatModel.agent == "" {
		return false
	}
	call := chatModel.transcript.agentCall(chatModel.agent)
	return call != nil && call.subagentCall().OwnWorktree
}

// worktreeRemoved tells that the shown subagent finished without changes,
// so the agent removed its worktree.
func (chatModel model) worktreeRemoved() bool {
	call := chatModel.transcript.agentCall(chatModel.agent)
	return call != nil && worktreeRemoved(call)
}

// ownEdits tells whether the tab lays a subagent's edits out from its
// calls: it has no snapshotted calls, e.g. in a session logged without them.
func (chatModel model) ownEdits() bool {
	if chatModel.agent == "" || chatModel.worktreeAgent() {
		return false
	}
	for _, toolUseID := range chatModel.calls.order {
		if call, known := chatModel.calls.snapshots.Call(toolUseID); known && call.Agent == chatModel.agent {
			return false
		}
	}
	return true
}

// viewScope is the scope the tab shows: a subagent's view shows the
// subagent's changes.
func (chatModel model) viewScope() changesScope {
	if chatModel.worktreeAgent() {
		return changesScope{kind: port.ScopeWorktree, agent: chatModel.agent}
	}
	if chatModel.agent != "" {
		return changesScope{kind: port.ScopeAgent, agent: chatModel.agent}
	}
	return chatModel.diffPane.scope
}

func (chatModel model) shownScope() port.DiffScope {
	scope := chatModel.viewScope()
	switch scope.kind {
	case port.ScopeToolCall:
		return port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: scope.toolUseID}
	case port.ScopeAgent:
		return port.DiffScope{Kind: port.ScopeAgent, Agent: scope.agent}
	case port.ScopeWorktree:
		return port.DiffScope{Kind: port.ScopeWorktree, Agent: scope.agent}
	}
	return port.DiffScope{Kind: port.ScopeTurn, Turn: chatModel.shownTurn()}
}

// scopeEndsNow tells whether the shown diff ends at the worktree, so the
// agent's work changes it.
func (chatModel model) scopeEndsNow() bool {
	if chatModel.agent != "" {
		call := chatModel.transcript.agentCall(chatModel.agent)
		return !chatModel.ownEdits() && call != nil && call.subagentRunning()
	}
	scope := chatModel.diffPane.scope
	switch scope.kind {
	case port.ScopeTurn:
		turnIndex := chatModel.shownTurn()
		return turnIndex > 0 && turnIndex == chatModel.newestTurn()
	case port.ScopeToolCall:
		call, known := chatModel.calls.snapshots.Call(scope.toolUseID)
		return known && !call.Finished()
	}
	return false
}

// scopeGrows tells whether the shown diff may change as calls finish.
func (chatModel model) scopeGrows() bool {
	kind := chatModel.viewScope().kind
	return chatModel.scopeEndsNow() || kind == port.ScopeWorktree || (!chatModel.ownEdits() && kind == port.ScopeAgent)
}

// diffKey is the load the tab shows; false when there is nothing to load,
// and emptyReason then says why.
func (chatModel model) diffKey() (diffKey, bool) {
	if chatModel.ownEdits() {
		return diffKey{agent: chatModel.agent, generation: chatModel.agentChangeCount(chatModel.agent)}, true
	}
	if chatModel.emptyReason() != "" {
		return diffKey{}, false
	}
	return diffKey{scope: chatModel.shownScope()}, true
}

// emptyReason explains a scope that has no diff to load.
func (chatModel model) emptyReason() string {
	if chatModel.ownEdits() {
		return ""
	}
	scope := chatModel.viewScope()
	switch scope.kind {
	case port.ScopeTurn:
		turnIndex := chatModel.shownTurn()
		if turnIndex == 0 {
			return "No turns yet. t shows another scope."
		}
		turns := chatModel.chat.Turns()
		position := slices.IndexFunc(turns, func(turn domain.Turn) bool { return turn.Index == turnIndex })
		if position >= 0 && len(turns[position].Before) == 0 {
			return fmt.Sprintf("Turn %d has no snapshots: its changes are unknown.", turnIndex)
		}
		if position < 0 && turnIndex != chatModel.chat.RunningTurn() {
			return fmt.Sprintf("Turn %d is unknown.", turnIndex)
		}
	case port.ScopeToolCall:
		if scope.toolUseID == "" {
			return "No tool call changed files yet. t shows another scope."
		}
		if _, known := chatModel.calls.snapshots.Call(scope.toolUseID); !known {
			return chatModel.callLabel(scope.toolUseID) + " has no snapshots: its changes are unknown."
		}
	case port.ScopeWorktree:
		if chatModel.worktreeRemoved() {
			return "The subagent changed no files: its worktree was removed."
		}
	case port.ScopeAgent:
		agents := chatModel.calls.snapshots.Agents()
		switch {
		case slices.Contains(agents, scope.agent):
		case len(agents) == 0 && chatModel.agent == "":
			return "No agent changed files yet. t shows another scope."
		case chatModel.scopeEndsNow():
			return capitalized(chatModel.agentLabel(scope.agent)) + " changed no files so far."
		default:
			return capitalized(chatModel.agentLabel(scope.agent)) + " changed no files."
		}
	}
	return ""
}

func (chatModel model) shownDiff() *loadedDiff {
	key, known := chatModel.diffKey()
	if !known {
		return nil
	}
	return chatModel.diffs[key]
}

// requestDiff loads the shown scope's diff while the tab is on screen: once,
// and again when outdated, but not under a selection, whose lines must stay.
func (chatModel *model) requestDiff() tea.Cmd {
	if !chatModel.pane.open || chatModel.pane.tab != changesTab {
		return nil
	}
	key, known := chatModel.diffKey()
	if !known {
		return nil
	}
	loaded, requested := chatModel.diffs[key]
	if key.agent != "" {
		if !requested {
			chatModel.diffs[key] = &loadedDiff{diffs: chatModel.agentDiffs(key.agent)}
		}
		return nil
	}
	switch {
	case !requested:
		chatModel.diffs[key] = &loadedDiff{pending: true, live: chatModel.scopeGrows()}
	case loaded.outdated && !loaded.pending && !loaded.loading && !chatModel.diffPane.review.active():
		loaded.outdated, loaded.loading, loaded.live = false, true, chatModel.scopeGrows()
	default:
		return nil
	}
	return renderDiffCmd(chatModel.ctx, chatModel.chat, key)
}

func renderDiffCmd(ctx context.Context, chat port.ChatSession, key diffKey) tea.Cmd {
	return func() tea.Msg {
		diffs, err := chat.RenderDiff(ctx, key.scope, port.DiffTarget{})
		return diffLoadedMsg{key: key, diffs: diffs, err: err}
	}
}

// diffLoaded takes a load in; a reload of the diff under a selection waits
// for the selection to end.
func (chatModel *model) diffLoaded(msg diffLoadedMsg) {
	loaded, requested := chatModel.diffs[msg.key]
	if !requested || !(loaded.pending || loaded.loading) {
		return
	}
	shownKey, _ := chatModel.diffKey()
	if loaded.loading && msg.key == shownKey && chatModel.diffPane.review.active() {
		loaded.loading, loaded.outdated = false, true
		return
	}
	loaded.pending, loaded.loading = false, false
	loaded.diffs, loaded.err = msg.diffs, msg.err
}

// reloadDiff loads the shown scope's diff again.
func (chatModel *model) reloadDiff() {
	if loaded := chatModel.shownDiff(); loaded != nil {
		loaded.outdated = true
	}
}

// refreshLive outdates the diffs the agent's work may have changed: the
// shown one loads again at once, others when shown again.
func (chatModel *model) refreshLive() {
	for _, loaded := range chatModel.diffs {
		if loaded.live {
			loaded.outdated = true
		}
	}
}

// showsLive tells whether the tab is on screen with a diff ending now.
func (chatModel model) showsLive() bool {
	return chatModel.pane.open && chatModel.pane.tab == changesTab && chatModel.scopeEndsNow()
}

func (chatModel *model) scheduleLiveTick() tea.Cmd {
	if chatModel.diffPane.ticking || !chatModel.showsLive() {
		return nil
	}
	chatModel.diffPane.ticking = true
	return tea.Tick(chatModel.liveInterval, func(time.Time) tea.Msg { return liveTickMsg{} })
}

func (chatModel *model) liveTick() {
	chatModel.diffPane.ticking = false
	if !chatModel.showsLive() {
		return
	}
	if loaded := chatModel.shownDiff(); loaded != nil && !loaded.pending && !loaded.loading {
		loaded.outdated = true
	}
}

// pinUnderSelection keeps a selection's turn in view when a newer one
// comes.
func (chatModel *model) pinUnderSelection() {
	scope := &chatModel.diffPane.scope
	if scope.kind == port.ScopeTurn && scope.latest && chatModel.diffPane.review.active() {
		scope.latest = false
	}
}

// turnRecorded keeps the tab current. A tab following the latest turn
// stays where it is when the new turn changed nothing, e.g. one answering
// a comment, so the commented diff stays in view.
func (chatModel *model) turnRecorded(turn domain.Turn) {
	chatModel.pinUnderSelection()
	scope := &chatModel.diffPane.scope
	unchanged := turn.Stats != nil && turn.Stats.FilesChanged == 0
	if scope.kind == port.ScopeTurn && scope.latest && unchanged && chatModel.newestTurn() == turn.Index {
		stops := chatModel.turnStops()
		if position := slices.Index(stops, turn.Index); position > 0 {
			scope.latest, scope.turn = false, stops[position-1]
		}
	}
	chatModel.refreshLive()
}

// cycleScope goes on from turn to tool call, agent and back.
func (chatModel *model) cycleScope() {
	scope := &chatModel.diffPane.scope
	scope.kind = (scope.kind + 1) % (port.ScopeAgent + 1)
	switch scope.kind {
	case port.ScopeTurn:
		scope.latest = true
	case port.ScopeToolCall:
		if _, known := chatModel.calls.snapshots.Call(scope.toolUseID); !known {
			scope.toolUseID = ""
			if stops := chatModel.callStops(); len(stops) > 0 {
				scope.toolUseID = stops[len(stops)-1]
			}
		}
	case port.ScopeAgent:
		if agents := chatModel.calls.snapshots.Agents(); len(agents) > 0 && !slices.Contains(agents, scope.agent) {
			scope.agent = agents[0]
		}
	}
}

// stepScope moves to an earlier (delta < 0) or later turn, call or agent.
func (chatModel *model) stepScope(delta int) {
	scope := &chatModel.diffPane.scope
	switch scope.kind {
	case port.ScopeTurn:
		stops := chatModel.turnStops()
		if len(stops) == 0 {
			return
		}
		position := len(stops) - 1
		if current := slices.Index(stops, chatModel.shownTurn()); current >= 0 {
			position = clamp(current+delta, len(stops))
		}
		scope.turn, scope.latest = stops[position], position == len(stops)-1
	case port.ScopeToolCall:
		if next := chatModel.stepCall(scope.toolUseID, delta); next != "" {
			scope.toolUseID = next
		}
	case port.ScopeAgent:
		agents := chatModel.calls.snapshots.Agents()
		if len(agents) == 0 {
			return
		}
		position := 0
		if current := slices.Index(agents, scope.agent); current >= 0 {
			position = clamp(current+delta, len(agents))
		}
		scope.agent = agents[position]
	}
}

// stepCall is the stop delta calls from toolUseID; a call that is no stop,
// e.g. one opened from the Tools tab, steps to its neighbours by time.
func (chatModel model) stepCall(toolUseID string, delta int) string {
	stops := chatModel.callStops()
	if len(stops) == 0 {
		return ""
	}
	if current := slices.Index(stops, toolUseID); current >= 0 {
		return stops[clamp(current+delta, len(stops))]
	}
	position, known := chatModel.calls.position[toolUseID]
	if !known {
		return stops[len(stops)-1]
	}
	if delta > 0 {
		for _, stop := range stops {
			if chatModel.calls.position[stop] > position {
				return stop
			}
		}
		return ""
	}
	for index := len(stops) - 1; index >= 0; index-- {
		if chatModel.calls.position[stops[index]] < position {
			return stops[index]
		}
	}
	return ""
}

func clamp(index, count int) int {
	return max(min(index, count-1), 0)
}

func (chatModel model) scopeLabel() string {
	if chatModel.ownEdits() {
		return "own edits"
	}
	scope := chatModel.viewScope()
	live := ""
	if chatModel.scopeEndsNow() {
		live = " (live)"
	}
	switch scope.kind {
	case port.ScopeToolCall:
		if scope.toolUseID == "" {
			return "no tool calls"
		}
		return chatModel.callLabel(scope.toolUseID) + live
	case port.ScopeAgent:
		return chatModel.agentLabel(scope.agent) + live
	case port.ScopeWorktree:
		if worktree, known := chatModel.transcript.worktrees.Of(scope.agent); known {
			return "worktree · " + worktree.Branch + live
		}
		return "worktree" + live
	}
	turnIndex := chatModel.shownTurn()
	if turnIndex == 0 {
		return "no turns"
	}
	return fmt.Sprintf("turn %d of %d", turnIndex, chatModel.newestTurn()) + live
}

// callLabel names a call by tool and argument, and the subagent that made it.
func (chatModel model) callLabel(toolUseID string) string {
	call, known := chatModel.transcript.calls[toolUseID]
	if !known {
		return "call " + shortID(toolUseID)
	}
	label := strings.TrimSpace(callName(call) + " " + callArgument(call, chatModel.transcript.rootDir))
	if parent := chatModel.transcript.agentCall(call.called.ParentToolUseID); parent != nil {
		label += " · " + agentName(parent)
	}
	return label
}

// agentLabel names an agent of the agent scope, "" being the main one.
func (chatModel model) agentLabel(agentID string) string {
	if agentID == "" {
		return "main agent"
	}
	if call := chatModel.transcript.agentCall(agentID); call != nil {
		return "agent: " + agentName(call)
	}
	return "agent: subagent"
}

// changesNote warns that the shown diff may hold changes of calls that ran
// at the same time; "" when none did.
func (chatModel model) changesNote() string {
	if chatModel.ownEdits() || chatModel.emptyReason() != "" {
		return ""
	}
	scope := chatModel.viewScope()
	var overlapping []string
	switch scope.kind {
	case port.ScopeToolCall:
		overlapping = chatModel.calls.snapshots.Overlaps(scope.toolUseID)
	case port.ScopeAgent:
		for _, step := range chatModel.calls.snapshots.AgentSteps(scope.agent) {
			for _, other := range chatModel.calls.snapshots.Overlaps(step.ToolUseID) {
				if !slices.Contains(overlapping, other) {
					overlapping = append(overlapping, other)
				}
			}
		}
	}
	if len(overlapping) == 0 {
		return ""
	}
	count := len(overlapping)
	subject := "overlaps"
	if scope.kind == port.ScopeAgent {
		subject = "steps overlap"
	}
	return fmt.Sprintf("%s with %d other %s: may contain their changes", subject, count, plural(count, "call", "calls"))
}

// changesHeight is the pane's height without the note line.
func (chatModel model) changesHeight() int {
	if chatModel.changesNote() != "" {
		return chatModel.bodyHeight() - 1
	}
	return chatModel.bodyHeight()
}

func capitalized(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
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
	_, diffHeight := paneHeights(chatModel.changesHeight(), len(changeRows(loaded.diffs)))
	if diff, _, known := chatModel.selectedFile(); known && diff.Fallback != "" {
		diffHeight--
	}
	if chatModel.diffPane.review.composing {
		diffHeight -= commentEditorHeight
	}
	diffHeight -= chatModel.threadStripHeight()
	return max(diffHeight, 1)
}

// syncChanges keeps the selected file and the cursor in view; another
// file starts with the cursor on its first change.
func (chatModel *model) syncChanges() {
	state := &chatModel.diffPane
	if state.scope.kind == port.ScopeTurn && state.scope.latest && chatModel.agent == "" {
		state.scope.turn = chatModel.shownTurn()
	}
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

	listHeight, _ := paneHeights(chatModel.changesHeight(), len(rows))
	top := index
	if top > 0 && rows[top-1].fileIndex < 0 {
		top--
	}
	offset := min(state.listOffset, top)
	offset = max(offset, index-listHeight+1)
	state.listOffset = max(min(offset, len(rows)-listHeight), 0)

	diffRows := chatModel.shownRows()
	cursorFor := fmt.Sprintf("%s/%s@%+v", file.Repo, file.Path(), chatModel.shownScope())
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

func (state changesState) keepCommentInView(offset, rowsHeight int) int {
	from, to := state.review.rangeOf(state.cursor)
	return state.review.keepInView(offset, from, to, rowsHeight)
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
		chatModel.notice = "a subagent's view shows its own changes: the main view has the other scopes"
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
			chatModel.cycleScope()
		case "[":
			chatModel.stepScope(-1)
		case "]":
			chatModel.stepScope(1)
		}
	case "r":
		if !state.review.active() {
			chatModel.reloadDiff()
		}
	case "v":
		chatModel.toggleSelection()
	case "c":
		return chatModel.startComment(), true
	case "R":
		return chatModel.replyInChanges(), true
	case "D", "S":
		return chatModel.openHostView(keystroke == "S"), true
	case "e":
		return chatModel.editSelectedFile(), true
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
		return append([]string{"j/k line", "v select", "c comment"}, chatModel.threadKeys("e edit", "pgup/pgdown scroll", "esc files")...)
	case chatModel.agent != "":
		return []string{"j/k file", "enter lines", "e edit", chatModel.nextTabHint(), "esc close"}
	case chatModel.diffPane.linesFocused:
		return append([]string{"j/k line", "v select", "c comment"}, chatModel.threadKeys("e edit", "pgup/pgdown scroll", "D host view", "S side by side", "esc files")...)
	}
	keys := []string{"j/k file", "enter lines", "t scope"}
	switch chatModel.diffPane.scope.kind {
	case port.ScopeTurn:
		keys = append(keys, "[/] turn")
	case port.ScopeToolCall:
		keys = append(keys, "[/] call")
	case port.ScopeAgent:
		keys = append(keys, "[/] agent")
	}
	return append(keys, "e edit", "D host view", "S side by side", "r reload", chatModel.nextTabHint(), "esc close")
}

// changesLines is the tab below its tab bar, height lines of width cells.
func (chatModel model) changesLines(width, height int) []string {
	if reason := chatModel.emptyReason(); reason != "" {
		return []string{dimStyle.Render(truncate(reason, width))}
	}
	var lines []string
	if note := chatModel.changesNote(); note != "" {
		lines = append(lines, warningStyle.Render(truncate("! "+note, width)))
		height--
	}
	loaded := chatModel.shownDiff()
	switch {
	case loaded == nil || loaded.pending:
		return append(lines, dimStyle.Render("loading…"))
	case loaded.err != nil:
		return append(lines, chatModel.diffErrorLines(loaded.err, width)...)
	case len(loaded.diffs) == 0:
		return append(lines, dimStyle.Render(chatModel.noChangesMessage()))
	}
	state := chatModel.diffPane
	rows := changeRows(loaded.diffs)
	selected := state.selectedRow(loaded, rows)
	listHeight, _ := paneHeights(height+1, len(rows))
	listEnd := len(lines) + listHeight
	for index := state.listOffset; index < min(state.listOffset+listHeight, len(rows)); index++ {
		lines = append(lines, renderChangeRow(loaded.diffs[rows[index].diffIndex], rows[index], width, index == selected))
	}
	for len(lines) < listEnd {
		lines = append(lines, "")
	}
	lines = append(lines, dimStyle.Render(strings.Repeat("─", width)))
	lines = append(lines, chatModel.diffLines(width)...)
	if strip := chatModel.threadStripLines(width); len(strip) > 0 {
		for len(lines) < height-len(strip) {
			lines = append(lines, "")
		}
		lines = append(lines, strip...)
	}
	return lines
}

func (chatModel model) noChangesMessage() string {
	scope := chatModel.viewScope()
	switch {
	case chatModel.ownEdits():
		return "The agent changed no files so far."
	case scope.kind == port.ScopeToolCall:
		return chatModel.callLabel(scope.toolUseID) + " changed no files."
	case scope.kind == port.ScopeAgent:
		return capitalized(chatModel.agentLabel(scope.agent)) + " changed no files."
	case scope.kind == port.ScopeWorktree && chatModel.scopeEndsNow():
		return "The subagent's worktree has no changes so far."
	case scope.kind == port.ScopeWorktree:
		return "The subagent's worktree has no changes."
	case chatModel.scopeEndsNow():
		return fmt.Sprintf("Turn %d changed no files so far.", chatModel.shownTurn())
	}
	return fmt.Sprintf("Turn %d changed no files.", chatModel.shownTurn())
}

// diffErrorLines explains a failed load; an agent's changes mixed up with
// another's are no fault, so they read as advice.
func (chatModel model) diffErrorLines(err error, width int) []string {
	if errors.Is(err, domain.ErrNoWorktree) {
		return []string{dimStyle.Render(truncate("The subagent's worktree is gone: merged, removed, or not made yet.", width))}
	}
	if errors.Is(err, domain.ErrNoAgentChanges) {
		return []string{dimStyle.Render(truncate(capitalized(chatModel.agentLabel(chatModel.viewScope().agent))+" changed no files.", width))}
	}
	if conflict, isConflict := errors.AsType[*domain.StepsConflictError](err); isConflict {
		advice := "Step through its tool calls instead: t to the tool call scope, s in the Tools tab to include subagents, then [ and ]."
		if chatModel.agent != "" {
			advice = "Step through its tool calls instead: d on them in the Tools tab of the main view."
		}
		message := fmt.Sprintf("The agent's changes to %s in %s overlap other changes on the same lines, so they cannot be shown on their own. %s",
			strings.Join(conflict.Paths, ", "), conflict.Repo, advice)
		return styledBlock(message, width, warningStyle)
	}
	return styledBlock("diff: "+err.Error(), width, errorStyle)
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
	threads := placeThreads(chatModel.threadViews(), file, rows)
	for index := state.diffOffset; index < min(state.diffOffset+rowsHeight, len(rows)); index++ {
		row := rows[index]
		gutter := diffGutter(state.review.selecting && index >= from && index <= to)
		text := fitLine(rowText(row), max(width-diffGutterWidth, 1))
		if state.linesFocused && index == state.cursor {
			text = highlightCursor(text, max(width-diffGutterWidth, 1))
		}
		lines = append(lines, gutter+chatModel.threadMarker(threads, file, row, index)+text)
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
		return lipgloss.NewStyle().Bold(true).Render(label) + strings.Repeat(" ", gap) + styleStat(stat, dimStyle, false)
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
	letter, letterStyle := "M", modifiedStyle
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
		return selectedStyle.Render(indent) + letterStyle.Reverse(true).Render(letter) +
			selectedStyle.Render(" "+label+strings.Repeat(" ", gap)) + styleStat(stat, selectedStyle, true)
	}
	return indent + letterStyle.Render(letter) + " " + label + strings.Repeat(" ", gap) + styleStat(stat, dimStyle, false)
}
