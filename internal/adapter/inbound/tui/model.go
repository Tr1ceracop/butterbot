package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const (
	inputHeight = 3
	// chatMargin is the blank space left and right of the chat's content.
	chatMargin = 2
	// inputFrame is what the input box adds around the textarea: border and
	// padding across, border plus the blank line above it down.
	inputFrameWidth  = 4
	inputFrameHeight = 3
)

var (
	statusStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	statusBusyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	headerStyle     = lipgloss.NewStyle().Bold(true)
	promptStyle     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("3")).Padding(0, 1)
	inputBoxStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Padding(0, 1)
	chatMarginStyle = lipgloss.NewStyle().Padding(0, chatMargin)
)

// updateMsg carries a chat update into the program; chatClosedMsg follows
// the last one.
type updateMsg struct{ update domain.ChatUpdate }
type chatClosedMsg struct{}

type model struct {
	ctx        context.Context
	chat       port.ChatSession
	name       string
	branch     string
	transcript transcript
	// streaming is a string, not a strings.Builder: the model is copied by value.
	streaming string
	thinking  bool

	viewport viewport.Model
	// itemStarts maps the viewport's content lines to transcript items, see
	// transcript.render.
	itemStarts []int
	mouse      bool
	input      textarea.Model
	spinner    spinner.Model
	spinning   bool
	width      int
	height     int

	sessionID   string
	agentModel  string
	busy        bool
	turn        int
	permissions []domain.PermissionRequested
	// runningTasks are the background tasks running now.
	runningTasks []domain.Task
	// awaitingTurn is set from sending a message until a turn starts.
	awaitingTurn bool
	stopped      bool
	stopErr      error
	quitArmed    bool
	// confirmingQuit asks whether to quit while a turn or background tasks
	// run; killOnQuit is the yes during a turn.
	confirmingQuit bool
	killOnQuit     bool
	// notice briefly confirms an action in the status bar, e.g. a copy.
	notice string

	pane pane
	// changes and markdown cache renderings of calls' details by call id;
	// copies of the model share them, and only Update writes to them.
	changes  map[string]*renderedChange
	markdown map[string]string

	diffPane changesState
	// diffs caches the Changes tab's loads and commented its marked lines;
	// like changes, shared by copies and written only by Update.
	diffs        map[diffKey]*loadedDiff
	commented    map[lineMark]bool
	commentInput textarea.Model
	// shiftEnterDistinct is set once the terminal confirms key
	// disambiguation; without it shift+enter may arrive as a plain enter.
	shiftEnterDistinct bool
}

func newModel(ctx context.Context, chat port.ChatSession, options Options) model {
	input := textarea.New()
	input.Placeholder = "Message the agent…"
	input.ShowLineNumbers = false
	input.Prompt = ""
	input.CharLimit = 0
	input.SetHeight(inputHeight)
	input.KeyMap.InsertNewline = newlineBinding()
	inputStyles := input.Styles()
	inputStyles.Focused.CursorLine = lipgloss.NewStyle()
	input.SetStyles(inputStyles)
	input.Focus()

	chatModel := model{
		ctx:          ctx,
		chat:         chat,
		name:         options.Name,
		branch:       options.Branch,
		mouse:        !options.NoMouse,
		spinner:      spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(toolStyle)),
		transcript:   transcript{rootDir: options.RootDir},
		viewport:     viewport.New(),
		input:        input,
		changes:      map[string]*renderedChange{},
		markdown:     map[string]string{},
		diffPane:     changesState{scope: changesScope{latest: true}},
		diffs:        map[diffKey]*loadedDiff{},
		commented:    map[lineMark]bool{},
		commentInput: newCommentInput(),
	}
	for _, notice := range options.Notices {
		if notice = strings.TrimSpace(notice); notice != "" {
			chatModel.transcript.warn(strings.TrimLeft(notice, "⚠ "))
		}
	}
	for _, entry := range chat.History() {
		chatModel.transcript.add(entry)
		if comments, isReview := entry.(domain.UserComments); isReview {
			chatModel.markComments(comments.Comments)
		}
	}
	// Nothing runs yet in this process: what a previous one left open is over.
	chatModel.transcript.stopAll()
	if turns := chat.Turns(); len(turns) > 0 {
		chatModel.turn = turns[len(turns)-1].Index
	}
	return chatModel
}

func (chatModel model) Init() tea.Cmd {
	return textarea.Blink
}

func (chatModel model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	updated, cmd := chatModel.update(msg)
	next := updated.(model)
	return next, tea.Batch(cmd, next.requestChange(), next.requestPermissionPreview(), next.requestDiff())
}

func (chatModel model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case changeRenderedMsg:
		chatModel.changes[msg.callID] = &renderedChange{diff: msg.diff, err: msg.err}
		chatModel.layout(false)
		return chatModel, nil
	case diffLoadedMsg:
		if loaded, requested := chatModel.diffs[msg.key]; requested && loaded.pending {
			chatModel.diffs[msg.key] = &loadedDiff{diffs: msg.diffs, err: msg.err}
		}
		chatModel.layout(false)
		return chatModel, nil
	case hostViewMsg:
		return chatModel, chatModel.runHostView(msg)
	case hostViewDoneMsg:
		if msg.err != nil {
			chatModel.notice = "host view: " + msg.err.Error()
		}
		return chatModel, nil
	case tea.KeyboardEnhancementsMsg:
		chatModel.shiftEnterDistinct = msg.SupportsKeyDisambiguation()
		return chatModel, nil
	case tea.WindowSizeMsg:
		chatModel.width, chatModel.height = msg.Width, msg.Height
		chatModel.layout(true)
		return chatModel, nil
	case updateMsg:
		chatModel.apply(msg.update)
		return chatModel, chatModel.startSpinner()
	case chatClosedMsg:
		chatModel.stopped = true
		chatModel.busy = false
		chatModel.runningTasks = nil
		chatModel.transcript.stopAll()
		chatModel.layout(false)
		return chatModel, nil
	case spinner.TickMsg:
		if !chatModel.animating() {
			chatModel.spinning = false
			return chatModel, nil
		}
		var cmd tea.Cmd
		chatModel.spinner, cmd = chatModel.spinner.Update(msg)
		chatModel.layout(false)
		return chatModel, cmd
	case tea.KeyPressMsg:
		return chatModel.handleKey(msg)
	case tea.MouseClickMsg:
		if chatModel.mouse && msg.Button == tea.MouseLeft {
			chatModel.click(msg.X, msg.Y)
		}
		return chatModel, nil
	case tea.MouseWheelMsg:
		if chatModel.mouse {
			chatModel.wheel(msg.X, msg.Y, msg.Button)
		}
		return chatModel, nil
	case tea.MouseMsg:
		return chatModel, nil
	}
	var inputCmd, commentCmd tea.Cmd
	chatModel.input, inputCmd = chatModel.input.Update(msg)
	if chatModel.diffPane.review.composing {
		chatModel.commentInput, commentCmd = chatModel.commentInput.Update(msg)
	}
	return chatModel, tea.Batch(inputCmd, commentCmd)
}

// animating tells whether something on screen shows the spinner.
func (chatModel model) animating() bool {
	return !chatModel.stopped && (chatModel.busy || chatModel.transcript.running())
}

func (chatModel *model) startSpinner() tea.Cmd {
	if chatModel.spinning || !chatModel.animating() {
		return nil
	}
	chatModel.spinning = true
	return chatModel.spinner.Tick
}

func (chatModel model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keystroke := msg.String()
	chatModel.notice = ""
	if chatModel.confirmingQuit {
		switch keystroke {
		case "y":
			chatModel.killOnQuit = chatModel.busy && !chatModel.stopped
			return chatModel, tea.Quit
		case "n", "esc":
			chatModel.confirmingQuit = false
		}
		return chatModel, nil
	}
	if keystroke != "ctrl+c" {
		chatModel.quitArmed = false
	}
	switch keystroke {
	case "ctrl+c":
		if chatModel.input.Value() != "" {
			chatModel.input.Reset()
			return chatModel, nil
		}
		if chatModel.stopped {
			return chatModel, tea.Quit
		}
		if chatModel.quitArmed {
			chatModel.quitArmed = false
			if chatModel.busy || len(chatModel.runningTasks) > 0 {
				chatModel.confirmingQuit = true
				return chatModel, nil
			}
			return chatModel, tea.Quit
		}
		chatModel.quitArmed = true
		return chatModel, nil
	}
	if keystroke == "alt+m" {
		chatModel.mouse = !chatModel.mouse
		return chatModel, nil
	}
	if chatModel.paneHasKeys() {
		return chatModel.handlePaneKey(msg)
	}
	switch keystroke {
	case "ctrl+o", "ctrl+d":
		tab := toolsTab
		if keystroke == "ctrl+d" {
			tab = changesTab
		}
		chatModel.openPane(tab)
		if tab == changesTab && !chatModel.diffPane.review.active() {
			chatModel.diffPane.scope = changesScope{latest: true}
		}
		chatModel.layout(true)
		return chatModel, nil
	case "tab":
		if chatModel.pane.open {
			chatModel.pane.focused = true
			chatModel.layout(false)
		}
		return chatModel, nil
	case "esc":
		if chatModel.interruptible() {
			chatModel.awaitingTurn = false
			chatModel.report(chatModel.chat.Interrupt(chatModel.ctx))
		}
		return chatModel, nil
	case "pgup":
		chatModel.viewport.PageUp()
		return chatModel, nil
	case "pgdown":
		chatModel.viewport.PageDown()
		return chatModel, nil
	case "ctrl+home":
		chatModel.viewport.GotoTop()
		return chatModel, nil
	case "ctrl+end":
		chatModel.viewport.GotoBottom()
		return chatModel, nil
	}
	if len(chatModel.permissions) > 0 {
		switch keystroke {
		case "y", "n":
			request := chatModel.permissions[0]
			chatModel.permissions = chatModel.permissions[1:]
			decision := domain.PermissionDecision{Allow: keystroke == "y"}
			chatModel.report(chatModel.chat.AnswerPermission(chatModel.ctx, request.RequestID, decision))
			chatModel.layout(false)
		}
		return chatModel, nil
	}
	if keystroke == "enter" {
		text := strings.TrimSpace(chatModel.input.Value())
		if text == "" || chatModel.stopped {
			return chatModel, nil
		}
		err := chatModel.chat.Send(chatModel.ctx, text)
		chatModel.awaitingTurn = chatModel.awaitingTurn || err == nil
		chatModel.report(err)
		chatModel.input.Reset()
		return chatModel, nil
	}
	var cmd tea.Cmd
	chatModel.input, cmd = chatModel.input.Update(msg)
	return chatModel, cmd
}

func (chatModel *model) apply(update domain.ChatUpdate) {
	switch update := update.(type) {
	case domain.EntryAdded:
		switch entry := update.Entry.(type) {
		case domain.AgentReply:
			if entry.ParentToolUseID == "" {
				chatModel.streaming = ""
			}
		case domain.TurnRecorded:
			chatModel.busy = false
			chatModel.thinking = false
			chatModel.streaming = ""
			chatModel.turnRecorded(entry.Turn)
		case domain.UserComments:
			chatModel.markComments(entry.Comments)
		}
		chatModel.transcript.add(update.Entry)
	case domain.ReplyStreamed:
		chatModel.thinking = false
		chatModel.streaming += update.Text
	case domain.ThinkingStreamed:
		chatModel.thinking = true
	case domain.SessionBound:
		chatModel.sessionID, chatModel.agentModel = update.SessionID, update.Model
	case domain.TurnStarted:
		chatModel.busy, chatModel.turn = true, update.Index
		chatModel.awaitingTurn = false
	case domain.TasksChanged:
		chatModel.runningTasks = update.Running
	case domain.PermissionAsked:
		chatModel.permissions = append(chatModel.permissions, update.Request)
	case domain.ChatWarning:
		chatModel.transcript.warn(update.Text)
	case domain.AgentStopped:
		chatModel.stopped, chatModel.stopErr = true, update.Err
		chatModel.busy = false
		chatModel.permissions = nil
		chatModel.runningTasks = nil
		chatModel.awaitingTurn = false
		chatModel.transcript.stopAll()
		if update.Err != nil {
			chatModel.transcript.warn("the agent stopped: " + update.Err.Error())
		}
	}
	chatModel.layout(false)
}

func (chatModel *model) report(err error) {
	if err != nil {
		chatModel.transcript.warn(err.Error())
		chatModel.layout(false)
	}
}

// layout sizes the parts and refreshes the transcript, following its end
// unless the user scrolled up.
func (chatModel *model) layout(resized bool) {
	if chatModel.width == 0 {
		return
	}
	following := chatModel.viewport.AtBottom() || resized
	chatWidth := chatModel.chatContentWidth()
	chatModel.input.SetWidth(max(chatWidth-inputFrameWidth, 1))
	chatModel.commentInput.SetWidth(max(chatModel.paneWidth()-diffGutterWidth-inputFrameWidth, 1))
	transcriptHeight := chatModel.bodyHeight() - inputHeight - inputFrameHeight - chatModel.promptHeight()
	chatModel.viewport.SetWidth(chatWidth)
	chatModel.viewport.SetHeight(max(transcriptHeight, 1))
	content, itemStarts := chatModel.transcript.render(chatWidth, chatModel.spinner.View(), chatModel.markedItem())
	if chatModel.streaming != "" {
		if chatModel.transcript.endsSpaced() {
			content += "\n"
		}
		content += "\n" + lipgloss.NewStyle().Width(chatWidth).Render(chatModel.streaming)
	}
	if missing := chatModel.viewport.Height() - lipgloss.Height(content); missing > 0 {
		content = strings.Repeat("\n", missing) + content
		for index := range itemStarts {
			itemStarts[index] += missing
		}
	}
	chatModel.itemStarts = itemStarts
	chatModel.viewport.SetContent(content)
	if following {
		chatModel.viewport.GotoBottom()
	}
	chatModel.syncPane()
	chatModel.syncChanges()
}

func (chatModel model) promptHeight() int {
	if prompt := chatModel.permissionView(); prompt != "" {
		return lipgloss.Height(prompt)
	}
	return 0
}

// markedItem is the chat item of the call the Tools tab shows, -1 for none.
func (chatModel model) markedItem() int {
	if !chatModel.pane.open || chatModel.pane.tab != toolsTab {
		return -1
	}
	if call := chatModel.selectedCall(); call != nil {
		return call.itemIndex
	}
	return -1
}

func (chatModel model) View() tea.View {
	parts := []string{chatModel.headerView(), chatModel.bodyView(), chatModel.statusView()}
	view := tea.NewView(strings.Join(parts, "\n"))
	view.AltScreen = true
	view.WindowTitle = "butterbot " + chatModel.name
	if chatModel.mouse {
		view.MouseMode = tea.MouseModeCellMotion
	}
	return view
}

// bodyView is everything between header and status bar: the chat, the
// chat and the pane side by side, the pane over the chat, or a call's
// detail on its own.
func (chatModel model) bodyView() string {
	width, height := chatModel.width, chatModel.bodyHeight()
	switch {
	case chatModel.paneHasKeys() && chatModel.pane.fullscreen:
		call := chatModel.selectedCall()
		if call == nil {
			return strings.Join(fitBlock(nil, width, height), "\n")
		}
		return strings.Join(fitBlock(chatModel.detailWindow(call, width, height), width, height), "\n")
	case chatModel.split():
		chatLines := fitBlock(strings.Split(chatModel.chatView(), "\n"), chatModel.chatWidth(), height)
		paneLines := chatModel.paneView(chatModel.paneWidth(), height)
		separator := dimStyle.Render("│")
		for index := range chatLines {
			chatLines[index] += separator + paneLines[index]
		}
		return strings.Join(chatLines, "\n")
	case chatModel.paneHasKeys():
		return strings.Join(chatModel.paneView(width, height), "\n")
	}
	return chatModel.chatView()
}

func (chatModel model) chatView() string {
	parts := []string{chatModel.viewport.View()}
	if prompt := chatModel.permissionView(); prompt != "" {
		parts = append(parts, prompt)
	}
	parts = append(parts, "", inputBoxStyle.Width(chatModel.chatContentWidth()).Render(chatModel.input.View()))
	return chatMarginStyle.Render(strings.Join(parts, "\n"))
}

// headerView names the workspace, its branch and model, and on the right
// the turn and what the agent does.
func (chatModel model) headerView() string {
	left := chatModel.name
	if chatModel.branch != "" {
		left += " · " + chatModel.branch
	}
	if chatModel.agentModel != "" {
		left += " · " + chatModel.agentModel
	}
	state := chatModel.state()
	if chatModel.busy && !chatModel.stopped {
		state = chatModel.spinner.View() + " " + state
	}
	if chatModel.turn > 0 {
		state = fmt.Sprintf("turn %d · %s", chatModel.turn, state)
	}
	right := " " + state
	left = truncate(left, max(chatModel.width-lipgloss.Width(right)-1, 10))
	gap := max(chatModel.width-lipgloss.Width(left)-lipgloss.Width(right), 1)
	return headerStyle.Render(left) + strings.Repeat(" ", gap) + statusStyle.Render(right)
}

func (chatModel model) state() string {
	switch {
	case chatModel.stopped:
		return "stopped"
	case len(chatModel.permissions) > 0:
		return "waiting for permission"
	case chatModel.busy && chatModel.thinking:
		return "thinking"
	case chatModel.busy:
		return "working"
	}
	return "idle"
}

// statusView lists the keys that do something right now, for the part
// that has focus.
func (chatModel model) statusView() string {
	var keys []string
	switch {
	case chatModel.confirmingQuit:
		return statusBusyStyle.Render(chatModel.quitQuestion())
	case chatModel.quitArmed:
		return statusBusyStyle.Render("ctrl+c again to quit")
	case chatModel.paneHasKeys():
		keys = chatModel.paneKeys()
	case chatModel.stopped:
		keys = []string{"ctrl+c quit"}
	case len(chatModel.permissions) > 0:
		keys = []string{"y allow", "n deny"}
		if chatModel.canInterrupt() {
			keys = append(keys, "esc interrupt")
		}
	default:
		keys = []string{"enter send", chatModel.newlineHint()}
		if chatModel.interruptible() {
			keys = append(keys, "esc interrupt")
		}
		if chatModel.pane.open {
			keys = append(keys, "tab pane")
		} else {
			keys = append(keys, "ctrl+o tools", "ctrl+d changes")
		}
		if chatModel.input.Value() != "" {
			keys = append(keys, "ctrl+c clear")
		}
	}
	if !chatModel.paneHasKeys() {
		if !chatModel.viewport.AtTop() {
			keys = append(keys, "pgup/pgdown scroll")
		}
		if !chatModel.viewport.AtBottom() {
			keys = append(keys, "ctrl+end newest")
		}
	}
	if chatModel.mouse {
		keys = append(keys, "alt+m select text")
	} else {
		keys = append(keys, "alt+m mouse on")
	}
	left := statusStyle.Render(strings.Join(keys, " · "))
	if chatModel.notice != "" {
		left = statusBusyStyle.Render(chatModel.notice) + statusStyle.Render(" · ") + left
	}
	if chatModel.paneHasKeys() && len(chatModel.permissions) > 0 {
		left = statusBusyStyle.Render("permission waiting: shift+tab") + statusStyle.Render(" · ") + left
	}
	var rightParts []string
	if !chatModel.mouse {
		rightParts = append(rightParts, statusBusyStyle.Render("mouse off"))
	}
	if chatModel.sessionID != "" {
		rightParts = append(rightParts, statusStyle.Render(shortID(chatModel.sessionID)))
	}
	if len(rightParts) == 0 {
		return ansi.Truncate(left, chatModel.width, "…")
	}
	right := strings.Join(rightParts, statusStyle.Render(" · "))
	left = ansi.Truncate(left, max(chatModel.width-lipgloss.Width(right)-1, 1), "…")
	gap := max(chatModel.width-lipgloss.Width(left)-lipgloss.Width(right), 1)
	return left + strings.Repeat(" ", gap) + right
}

// newlineBinding lists fallbacks for shift+enter: without key disambiguation
// (e.g. tmux without extended-keys) the terminal sends it as a plain enter.
func newlineBinding() key.Binding {
	return key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"))
}

// newlineHint names shift+enter only once the terminal answered the Kitty
// keyboard query; one that doesn't may still distinguish it via
// modifyOtherKeys, but ctrl+j works everywhere.
func (chatModel model) newlineHint() string {
	if chatModel.shiftEnterDistinct {
		return "shift+enter newline"
	}
	return "ctrl+j newline"
}

func (chatModel model) quitQuestion() string {
	if chatModel.busy {
		return "A turn is running. Quit and stop the agent? y/n"
	}
	noun := "background task"
	if !slices.ContainsFunc(chatModel.runningTasks, func(task domain.Task) bool { return task.Kind != domain.TaskSubagent }) {
		noun = "background agent"
	}
	count := len(chatModel.runningTasks)
	return fmt.Sprintf("%d %s running. Quit and stop %s? y/n", count, plural(count, noun, noun+"s"), plural(count, "it", "them"))
}

func (chatModel model) paneKeys() []string {
	if chatModel.pane.tab == changesTab {
		return chatModel.changesKeys()
	}
	call := chatModel.selectedCall()
	if chatModel.pane.fullscreen {
		keys := []string{"j/k select", "pgup/pgdown scroll"}
		if call != nil && call.kind() == domain.ToolCommand {
			keys = append(keys, "y copy")
		}
		return append(keys, "esc back")
	}
	keys := []string{"j/k select", "enter full screen"}
	if call != nil {
		if call.isSubagent() && len(call.subagentCalls) > 0 {
			keys = append(keys, "l/h expand/collapse")
		}
		if call.kind() == domain.ToolCommand {
			keys = append(keys, "y copy")
		}
	}
	return append(keys, "pgup/pgdown detail", "tab changes", "shift+tab input", "esc close")
}

// interruptible tells whether esc has something to stop: a turn, one about
// to start for a sent message, or background tasks.
func (chatModel model) interruptible() bool {
	active := chatModel.busy || chatModel.awaitingTurn || len(chatModel.runningTasks) > 0
	return active && !chatModel.stopped && chatModel.canInterrupt()
}

func (chatModel model) canInterrupt() bool {
	return chatModel.chat.Capabilities().Interrupt
}

func shortID(sessionID string) string {
	if len(sessionID) > 8 {
		return sessionID[:8]
	}
	return sessionID
}
