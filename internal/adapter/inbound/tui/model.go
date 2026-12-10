package tui

import (
	"context"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const (
	// inputContentLimit caps the input's rows; without it the textarea
	// refuses lines past its MaxHeight, which here only bounds its view.
	inputContentLimit = 10000
	// chatMargin is the blank space left and right of the chat's content.
	chatMargin = 2
	// headerMargin sets the header frame a little wider than the chat's.
	headerMargin = chatMargin / 2
	// inputFrame is what the input box adds around the textarea: border and
	// padding across, border plus the blank line above it down.
	inputFrameWidth  = 4
	inputFrameHeight = 3

	inputPlaceholder = "Message the agent…"
	readOnlyNote     = "Read-only: comments on changes go to the main agent · :agent main to write"

	// liveRefreshInterval reloads a shown diff that ends at the worktree,
	// which the agent's commands may change without a call finishing.
	liveRefreshInterval = 5 * time.Second
)

var (
	headerStyle       = lipgloss.NewStyle().Bold(true)
	chatMarginStyle   = lipgloss.NewStyle().Padding(0, chatMargin)
	headerMarginStyle = lipgloss.NewStyle().Padding(0, headerMargin)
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
	// agentSpoke ends the splash: the agent's first output arrived.
	agentSpoke bool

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
	question    questionDialog
	// runningTasks are the background tasks running now.
	runningTasks []domain.Task
	// awaitingTurn is set from sending a message until a turn starts or
	// the running turn took it.
	awaitingTurn bool
	// pending are the messages the agent has not taken yet; they show at
	// the chat's end until it does.
	pending []domain.PendingMessage
	stopped bool
	stopErr error
	// confirmingQuit asks whether to quit while a turn or background tasks
	// run; killOnQuit is the yes during a turn.
	confirmingQuit bool
	killOnQuit     bool
	// notice briefly confirms an action in the status bar, e.g. a copy.
	notice string
	// background is the terminal's, nil until it answers the query.
	// It's painted only on a true colour terminal: anything else rounds it
	// to a palette colour that is far off.
	// themedBackground keeps a theme's background over the terminal's.
	background       color.Color
	themedBackground bool
	trueColor        bool

	pane pane
	// changes and markdown cache renderings of calls' details by call id;
	// copies of the model share them, and only Update writes to them.
	changes  map[string]*renderedChange
	markdown map[string]string
	// editor opens a file, e.g. the input's text, in an external editor.
	editor fileEditor

	diffPane changesState
	// calls follows every call's snapshots, shared by copies like changes.
	calls *callLog
	// liveInterval is how often a diff ending now is reloaded.
	liveInterval time.Duration
	// mcpPollInterval is how often :mcps asks for the servers while a
	// sign-in waits for the browser.
	mcpPollInterval time.Duration
	// openURL opens a sign-in page in the user's browser.
	openURL func(url string) error
	// diffs caches the Changes tab's loads and commented its marked lines;
	// like changes, shared by copies and written only by Update.
	diffs     map[diffKey]*loadedDiff
	commented map[lineMark]commentMark
	// unlogged are the comments and replies sent to the agent that the
	// log does not hold yet.
	unlogged     []domain.ReviewComment
	commentInput textarea.Model
	// agent is the agent whose view the window shows, "" for the main one.
	agent string
	// agentOffsets keeps each view's scroll position while another shows.
	agentOffsets map[string]int
	agentFilter  agentFilter
	// contexts holds each agent's context usage by agent, like agent;
	// shared by copies like changes.
	contexts   map[string]domain.ContextUsage
	rateLimits []domain.RateLimit
	// usageOpen shows :usage instead of the chat.
	usageOpen     bool
	modelChoice   modelChoice
	sessionChoice sessionChoice
	mcpView       mcpView
	forgesView    forgesView
	// forgeSettings is what :forges edits; nil offers no forges.
	forgeSettings port.ForgeSettings
	// listSessions lists the sessions :sessions offers; nil offers none.
	listSessions func() ([]domain.SessionSummary, error)
	// reviewer is what :review shows; nil offers no review.
	reviewer   port.Review
	reviewPage reviewPage
	// splitWidths are the left sides' widths the user moved the separators
	// to, 0 for a split's default; drawn clamped to the window.
	splitWidths [splitCount]int
	splitDrag   splitDrag
	// startCmd is what Init runs for the view the model starts on.
	startCmd tea.Cmd
	// exit is what the user left for, set before quitting.
	exit Exit

	// The editor in focus, the input or the comment editor, is in normal
	// mode unless inserting. scrolling is normal mode's k gone past the
	// input's top into the chat. pendingKey is the first key of "dd"/"gg".
	inserting  bool
	scrolling  bool
	pendingKey string
	command    commandLine
}

func newModel(ctx context.Context, chat port.ChatSession, options Options) model {
	input := textarea.New()
	input.Placeholder = inputPlaceholder
	input.ShowLineNumbers = false
	input.Prompt = ""
	input.CharLimit = 0
	input.DynamicHeight = true
	input.MaxContentHeight = inputContentLimit
	input.SetHeight(1)
	input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("enter"))
	inputStyles := input.Styles()
	inputStyles.Focused.CursorLine = lipgloss.NewStyle()
	input.SetStyles(inputStyles)
	input.Focus()

	chatModel := model{
		ctx:              ctx,
		chat:             chat,
		sessionID:        chat.SessionID(),
		listSessions:     options.ListSessions,
		reviewer:         options.Review,
		forgeSettings:    options.Forges,
		name:             options.Name,
		branch:           options.Branch,
		mouse:            true,
		spinner:          spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(toolStyle)),
		transcript:       transcript{rootDir: options.RootDir},
		viewport:         viewport.New(),
		input:            input,
		changes:          map[string]*renderedChange{},
		markdown:         map[string]string{},
		editor:           externalEditor,
		calls:            newCallLog(),
		liveInterval:     liveRefreshInterval,
		openURL:          openInBrowser,
		mcpPollInterval:  2 * time.Second,
		diffs:            map[diffKey]*loadedDiff{},
		commented:        map[lineMark]commentMark{},
		contexts:         map[string]domain.ContextUsage{},
		commentInput:     newCommentInput(),
		diffPane:         changesState{scope: latestTurnScope()},
		background:       options.Theme.backgroundColor(),
		themedBackground: options.Theme.backgroundColor() != nil,
	}
	for _, notice := range options.Notices {
		if notice = strings.TrimSpace(notice); notice != "" {
			chatModel.transcript.warn(strings.TrimLeft(notice, "⚠ "))
		}
	}
	for _, entry := range chat.History() {
		chatModel.transcript.add(entry)
		chatModel.calls.add(entry)
		chatModel.agentSpoke = chatModel.agentSpoke || isAgentOutput(entry)
		if comments, isReview := entry.(domain.UserComments); isReview {
			chatModel.markComments(comments.Comments)
		}
	}
	chatModel.sessionChoice.open = options.OpenSessions && chatModel.canSwitchSessions()
	if options.OpenReview {
		chatModel.startCmd = chatModel.startReview(options.ReviewRepo)
	}
	if options.OpenForges {
		chatModel.startCmd = chatModel.openForges()
	}
	// Nothing runs yet in this process: what a previous one left open is over.
	chatModel.transcript.stopAll()
	if turns := chat.Turns(); len(turns) > 0 {
		chatModel.turn = turns[len(turns)-1].Index
	}
	return chatModel
}

func (chatModel model) Init() tea.Cmd {
	var loadSessions tea.Cmd
	if chatModel.sessionChoice.open {
		loadSessions = chatModel.loadSessions()
	}
	return tea.Batch(textarea.Blink, tea.RequestBackgroundColor, loadSessions, chatModel.startCmd)
}

func (chatModel model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	updated, cmd := chatModel.update(msg)
	next := updated.(model)
	cmd = tea.Batch(cmd, next.requestChange(), next.requestPermissionPreview(), next.requestDiff(), next.scheduleLiveTick(), next.requestReviewDiff())
	return next, cmd
}

func (chatModel model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		if !chatModel.themedBackground {
			chatModel.background = msg.Color
		}
		return chatModel, nil
	case tea.ColorProfileMsg:
		chatModel.trueColor = msg.Profile == colorprofile.TrueColor
		return chatModel, nil
	case changeRenderedMsg:
		chatModel.changes[msg.callID] = &renderedChange{diff: msg.diff, err: msg.err}
		chatModel.layout(false)
		return chatModel, nil
	case diffLoadedMsg:
		chatModel.diffLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case reviewOpenedMsg:
		cmd := chatModel.reviewOpened(msg)
		chatModel.layout(false)
		return chatModel, cmd
	case mergeRequestChosenMsg:
		cmd := chatModel.mergeRequestChosen(msg)
		chatModel.layout(false)
		return chatModel, cmd
	case reviewThreadsLoadedMsg:
		chatModel.reviewThreadsLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case reviewDiffLoadedMsg:
		chatModel.reviewDiffLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case reviewGeneralLoadedMsg:
		chatModel.reviewGeneralLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case reviewDraftsLoadedMsg:
		chatModel.reviewDraftsLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case reviewDraftWrittenMsg:
		chatModel.reviewDraftWritten(msg)
		chatModel.layout(false)
		return chatModel, nil
	case reviewResolvedMsg:
		chatModel.reviewResolved(msg)
		chatModel.layout(false)
		return chatModel, nil
	case reviewSubmittedMsg:
		cmd := chatModel.reviewSubmitted(msg)
		chatModel.layout(false)
		return chatModel, cmd
	case liveTickMsg:
		chatModel.liveTick()
		return chatModel, nil
	case hostViewMsg:
		return chatModel, chatModel.runHostView(msg)
	case promptEditedMsg:
		chatModel.promptEdited(msg)
		chatModel.layout(false)
		return chatModel, nil
	case fileEditedMsg:
		chatModel.fileEdited(msg)
		return chatModel, nil
	case hostViewDoneMsg:
		if msg.err != nil {
			chatModel.notice = "host view: " + msg.err.Error()
		}
		return chatModel, nil
	case tea.WindowSizeMsg:
		chatModel.width, chatModel.height = msg.Width, msg.Height
		chatModel.layout(true)
		return chatModel, nil
	case modelsLoadedMsg:
		chatModel.modelsLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case modelSetMsg:
		chatModel.modelSet(msg)
		chatModel.layout(false)
		return chatModel, nil
	case mcpServersLoadedMsg:
		chatModel.mcpServersLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case mcpReconnectedMsg:
		chatModel.mcpReconnected(msg)
		chatModel.layout(false)
		return chatModel, nil
	case mcpSignInStartedMsg:
		cmd := chatModel.mcpSignInStarted(msg)
		chatModel.layout(false)
		return chatModel, cmd
	case mcpSignInFinishedMsg:
		cmd := chatModel.mcpSignInFinished(msg)
		chatModel.layout(false)
		return chatModel, cmd
	case mcpPollMsg:
		return chatModel, chatModel.mcpPolled(msg)
	case forgesLoadedMsg:
		chatModel.forgesLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case forgeSuggestedMsg:
		chatModel.forgeSuggested(msg)
		chatModel.layout(false)
		return chatModel, nil
	case forgeSavedMsg:
		cmd := chatModel.forgeSaved(msg)
		chatModel.layout(false)
		return chatModel, cmd
	case forgeCheckedMsg:
		chatModel.forgeChecked(msg)
		chatModel.layout(false)
		return chatModel, nil
	case tea.PasteMsg:
		if chatModel.forgesView.open && chatModel.forgesView.form != nil && !chatModel.command.active {
			chatModel.pasteIntoForgeForm(msg.Content)
			chatModel.layout(false)
			return chatModel, nil
		}
		if chatModel.mcpView.open && chatModel.mcpView.signIn != nil && !chatModel.command.active {
			chatModel.pasteMCPRedirect(msg.Content)
			chatModel.layout(false)
			return chatModel, nil
		}
	case sessionsLoadedMsg:
		chatModel.sessionsLoaded(msg)
		chatModel.layout(false)
		return chatModel, nil
	case sessionFoundMsg:
		cmd := chatModel.sessionFound(msg)
		chatModel.layout(false)
		return chatModel, cmd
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
			if chatModel.pressSeparator(msg.X, msg.Y) {
				chatModel.layout(false)
				return chatModel, nil
			}
			cmd := chatModel.click(msg.X, msg.Y)
			return chatModel, cmd
		}
		return chatModel, nil
	case tea.MouseMotionMsg:
		if chatModel.mouse && chatModel.splitDrag.active {
			chatModel.dragSeparator(msg.X)
			chatModel.layout(false)
		}
		return chatModel, nil
	case tea.MouseReleaseMsg:
		if chatModel.splitDrag.active {
			chatModel.dragSeparator(msg.X)
			chatModel.splitDrag.active = false
			chatModel.layout(false)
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
	if chatModel.agent == "" {
		inputHeight := chatModel.input.Height()
		chatModel.input, inputCmd = chatModel.input.Update(msg)
		if chatModel.input.Height() != inputHeight {
			chatModel.layout(false)
		}
	}
	if chatModel.commentSelection().composing || chatModel.reviewPage.submit != nil {
		chatModel.commentInput, commentCmd = chatModel.commentInput.Update(msg)
	}
	return chatModel, tea.Batch(inputCmd, commentCmd)
}

// animating tells whether something on screen shows the spinner.
func (chatModel model) animating() bool {
	return !chatModel.stopped && (chatModel.busy || chatModel.transcript.running()) || chatModel.forgesView.checking() || chatModel.reviewPage.forgeBusy != ""
}

func (chatModel *model) startSpinner() tea.Cmd {
	if chatModel.spinning || !chatModel.animating() {
		return nil
	}
	chatModel.spinning = true
	return chatModel.spinner.Tick
}

// handleKey routes a key by mode: the quit question, the command line,
// the editor in insert mode, the pane, then normal mode.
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
			chatModel.exit = Exit{}
		}
		return chatModel, nil
	}
	if keystroke == "ctrl+c" {
		chatModel.interruptOrClear()
		chatModel.layout(false)
		return chatModel, nil
	}
	if chatModel.command.active {
		cmd := chatModel.handleCommandKey(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.forgesView.open && (chatModel.forgesView.form != nil || chatModel.forgesView.deleting != "") {
		cmd := chatModel.handleForgesKey(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.reviewPage.open {
		cmd := chatModel.handleReviewKey(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.diffPane.review.composing && chatModel.paneHasKeys() {
		cmd := chatModel.handleCommentKey(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.question.typing && chatModel.shownQuestions() != nil && !chatModel.paneHasKeys() {
		chatModel.handleQuestionKey(msg)
		chatModel.layout(false)
		return chatModel, nil
	}
	if keystroke == "ctrl+g" && chatModel.agent == "" && !chatModel.paneHasKeys() {
		return chatModel, chatModel.editPrompt()
	}
	if chatModel.inserting {
		if keystroke == "esc" {
			chatModel.inserting = false
			chatModel.layout(false)
			return chatModel, nil
		}
		var cmd tea.Cmd
		chatModel.input, cmd = chatModel.input.Update(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.mcpView.open && chatModel.mcpView.signIn != nil {
		cmd := chatModel.handleMCPKey(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if keystroke == ":" {
		cmd := chatModel.openCommandLine()
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.usageOpen {
		chatModel.handleUsageKey(keystroke)
		chatModel.layout(false)
		return chatModel, nil
	}
	if chatModel.modelChoice.open {
		cmd := chatModel.handleModelsKey(keystroke)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.sessionChoice.open {
		cmd := chatModel.handleSessionsKey(keystroke)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.mcpView.open {
		cmd := chatModel.handleMCPKey(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if chatModel.forgesView.open {
		cmd := chatModel.handleForgesKey(msg)
		chatModel.layout(false)
		return chatModel, cmd
	}
	if direction, separatorKey := separatorDirection(keystroke); separatorKey && chatModel.split() && !chatModel.pane.fullscreen {
		chatModel.stepSeparator(chatPaneSplit, direction)
		chatModel.layout(false)
		return chatModel, nil
	}
	if chatModel.paneHasKeys() {
		return chatModel.handlePaneKey(msg)
	}
	if chatModel.shownQuestions() != nil {
		chatModel.handleQuestionKey(msg)
		chatModel.layout(false)
		return chatModel, nil
	}
	if len(chatModel.permissions) > 0 && (keystroke == "y" || keystroke == "n") {
		chatModel.answerPermission(keystroke == "y")
		chatModel.layout(false)
		return chatModel, nil
	}
	cmd := chatModel.handleNormalKey(keystroke)
	chatModel.layout(false)
	return chatModel, cmd
}

func (chatModel *model) answerPermission(allow bool) {
	request := chatModel.permissions[0]
	chatModel.permissions = chatModel.permissions[1:]
	chatModel.report(chatModel.chat.AnswerPermission(chatModel.ctx, request.RequestID, domain.PermissionDecision{Allow: allow}))
}

// interruptOrClear stops what runs, else empties the input; quitting is :q.
func (chatModel *model) interruptOrClear() {
	switch {
	case chatModel.interruptible():
		chatModel.awaitingTurn = false
		chatModel.report(chatModel.chat.Interrupt(chatModel.ctx))
		chatModel.notice = "interrupted"
	case chatModel.input.Value() != "" && chatModel.agent == "":
		chatModel.input.Reset()
	default:
		chatModel.notice = "nothing to interrupt; :q quits"
	}
}

// handleNormalKey edits the input like vim's normal mode and sends it on
// enter. j and k move through the input; above its first line k scrolls
// the chat, and j hands back to the input once the chat is at its end.
// A subagent's view has no input: j and k only scroll.
func (chatModel *model) handleNormalKey(keystroke string) tea.Cmd {
	scrolling := chatModel.scrolling || chatModel.agent != ""
	chatModel.scrolling = false
	switch keystroke {
	case "enter":
		if chatModel.agent == "" {
			chatModel.send()
		}
		return nil
	case "tab":
		if chatModel.pane.open {
			chatModel.pane.focused = true
		}
		return nil
	case "pgup":
		chatModel.viewport.PageUp()
		return nil
	case "pgdown":
		chatModel.viewport.PageDown()
		return nil
	case "ctrl+home":
		chatModel.viewport.GotoTop()
		return nil
	case "ctrl+end":
		chatModel.viewport.GotoBottom()
		return nil
	case "k", "up":
		if scrolling || atFirstRow(&chatModel.input) {
			chatModel.viewport.ScrollUp(1)
			chatModel.scrolling = true
			return nil
		}
	case "j", "down":
		if scrolling {
			chatModel.scrolling = !chatModel.viewport.AtBottom()
			chatModel.viewport.ScrollDown(1)
			return nil
		}
	}
	if chatModel.agent != "" {
		return nil
	}
	_, insert := editNormal(&chatModel.input, &chatModel.pendingKey, keystroke)
	if insert {
		chatModel.inserting = true
	}
	return nil
}

func (chatModel *model) send() {
	text := strings.TrimSpace(chatModel.input.Value())
	if text == "" || chatModel.stopped {
		return
	}
	err := chatModel.chat.Send(chatModel.ctx, text)
	chatModel.awaitingTurn = chatModel.awaitingTurn || err == nil
	chatModel.report(err)
	chatModel.input.Reset()
}

func (chatModel *model) apply(update domain.ChatUpdate) {
	switch update := update.(type) {
	case domain.EntryAdded:
		chatModel.calls.add(update.Entry)
		chatModel.agentSpoke = chatModel.agentSpoke || isAgentOutput(update.Entry)
		switch entry := update.Entry.(type) {
		case domain.AgentReply:
			if entry.ParentToolUseID == "" {
				chatModel.streaming = ""
				chatModel.thinking = false
			}
		case domain.ToolCalled:
			if entry.ParentToolUseID == "" {
				chatModel.thinking = false
			}
		case domain.TurnRecorded:
			chatModel.busy = false
			chatModel.thinking = false
			chatModel.streaming = ""
			chatModel.turnRecorded(entry.Turn)
		case domain.ToolFinished:
			if call, known := chatModel.transcript.calls[entry.ToolUseID]; !known || call.kind().ChangesFiles() {
				chatModel.refreshLive()
			}
		case domain.UserComments:
			chatModel.markComments(entry.Comments)
			chatModel.commentsLogged(entry.Comments)
		}
		chatModel.transcript.add(update.Entry)
	case domain.ReplyStreamed:
		chatModel.agentSpoke = true
		chatModel.thinking = false
		chatModel.streaming += update.Text
	case domain.ThinkingStreamed:
		chatModel.agentSpoke = true
		chatModel.thinking = true
	case domain.SessionBound:
		chatModel.sessionID, chatModel.agentModel = update.SessionID, update.Model
	case domain.ModelChanged:
		chatModel.modelChanged(update.Model)
	case domain.TurnStarted:
		chatModel.busy, chatModel.turn = true, update.Index
		chatModel.awaitingTurn = false
		chatModel.pinUnderSelection()
		chatModel.refreshLive()
	case domain.MessagesPending:
		chatModel.pending = update.Messages
		if len(update.Messages) == 0 {
			chatModel.awaitingTurn = false
		}
	case domain.TasksChanged:
		chatModel.runningTasks = update.Running
	case domain.ContextChanged:
		chatModel.contexts[update.Agent] = update.Usage
	case domain.RateLimitsChanged:
		chatModel.rateLimits = update.Limits
	case domain.PermissionAsked:
		chatModel.permissions = append(chatModel.permissions, update.Request)
		chatModel.syncQuestion()
	case domain.ChatWarning:
		chatModel.transcript.warn(update.Text)
	case domain.AgentStopped:
		chatModel.stopped, chatModel.stopErr = true, update.Err
		chatModel.busy = false
		chatModel.permissions = nil
		chatModel.question = questionDialog{}
		chatModel.runningTasks = nil
		chatModel.awaitingTurn = false
		chatModel.pending = nil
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
	chatWidth := chatModel.transcriptWidth()
	chatModel.input.MaxHeight = chatModel.inputMaxHeight()
	chatModel.input.SetWidth(max(chatModel.chatContentWidth()-inputFrameWidth, 1))
	diffWidth := chatModel.paneWidth()
	switch {
	case chatModel.reviewPage.threadPane.open:
		_, diffWidth = chatModel.threadPaneWidths()
	case chatModel.reviewPage.open:
		_, diffWidth = chatModel.reviewWidths()
	}
	commentWidth := diffWidth - diffGutterWidth
	switch {
	case chatModel.reviewPage.submit != nil:
		commentWidth = chatModel.width - 2*chatMargin
	case chatModel.reviewPage.open && chatModel.reviewPage.tab == reviewOverviewTab:
		commentWidth = chatModel.overviewDetailTextWidth() - diffGutterWidth
	}
	chatModel.commentInput.SetWidth(max(commentWidth-inputFrameWidth, 1))
	transcriptHeight := chatModel.bodyHeight() - chatModel.input.Height() - inputFrameHeight - chatModel.promptHeight()
	chatModel.viewport.SetWidth(chatWidth)
	chatModel.viewport.SetHeight(max(transcriptHeight, 1))
	content, itemStarts := chatModel.transcript.render(chatModel.agent, chatWidth, chatModel.spinner.View(), chatModel.markedItem())
	if chatModel.streaming != "" && chatModel.agent == "" {
		if chatModel.transcript.endsSpaced() {
			content += "\n"
		}
		content += "\n" + lipgloss.NewStyle().Width(chatWidth).Render(chatModel.streaming)
	}
	if activity := chatModel.activityView(); activity != "" {
		if chatModel.transcript.endsSpaced() || chatModel.streaming != "" {
			content += "\n"
		}
		content += "\n" + activity
	}
	if len(chatModel.pending) > 0 && chatModel.agent == "" {
		content += "\n\n" + renderPending(chatModel.pending, chatWidth)
	}
	if missing := chatModel.viewport.Height() - lipgloss.Height(content); missing > 0 {
		padding := strings.Repeat("\n", missing)
		if chatModel.showsSplash() && !chatModel.reviewPage.open {
			if mascot := splash(chatWidth, missing); mascot != "" {
				padding = mascot
			}
		}
		content = padding + content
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
	if chatModel.diffPane.jump != nil {
		chatModel.applyChangesJump()
		chatModel.syncChanges()
	}
	chatModel.syncReview()
	if chatModel.reviewPage.jump != nil {
		chatModel.applyReviewJump()
		chatModel.syncReview()
	}
}

// inputMaxHeight lets the input grow to half the body, then it scrolls.
func (chatModel model) inputMaxHeight() int {
	return max(chatModel.bodyHeight()/2-inputFrameHeight, 1)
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
		return call.itemIn(chatModel.agent)
	}
	return -1
}

func (chatModel model) View() tea.View {
	parts := []string{chatModel.headerView()}
	if chatModel.command.active {
		parts = append(parts, chatModel.commandLineView())
	}
	parts = append(parts, chatModel.bodyView(), chatModel.statusView())
	content := strings.Join(parts, "\n")
	if chatModel.background != nil && chatModel.trueColor {
		content = paintBackground(content, chatModel.background, chatModel.width, chatModel.height)
	}
	view := tea.NewView(content)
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
	case chatModel.reviewPage.open:
		return strings.Join(chatModel.reviewLines(width, height), "\n")
	case chatModel.paneHasKeys() && chatModel.pane.fullscreen:
		call := chatModel.selectedCall()
		if call == nil {
			return strings.Join(fitBlock(nil, width, height), "\n")
		}
		return strings.Join(fitBlock(chatModel.detailWindow(call, width, height), width, height), "\n")
	case chatModel.split():
		chatLines := fitBlock(strings.Split(chatModel.chatView(), "\n"), chatModel.chatWidth(), height)
		if chatModel.usageOpen {
			chatLines = chatModel.usageLines(chatModel.chatWidth(), height)
		}
		if chatModel.modelChoice.open {
			chatLines = chatModel.modelsLines(chatModel.chatWidth(), height)
		}
		if chatModel.sessionChoice.open {
			chatLines = chatModel.sessionsLines(chatModel.chatWidth(), height)
		}
		if chatModel.mcpView.open {
			chatLines = chatModel.mcpLines(chatModel.chatWidth(), height)
		}
		if chatModel.forgesView.open {
			chatLines = chatModel.forgesLines(chatModel.chatWidth(), height)
		}
		paneLines := chatModel.paneView(chatModel.paneWidth(), height)
		separator := dimStyle.Render("│")
		for index := range chatLines {
			chatLines[index] += separator + paneLines[index]
		}
		return strings.Join(chatLines, "\n")
	case chatModel.paneHasKeys():
		return strings.Join(chatModel.paneView(width, height), "\n")
	case chatModel.usageOpen:
		return strings.Join(chatModel.usageLines(width, height), "\n")
	case chatModel.modelChoice.open:
		return strings.Join(chatModel.modelsLines(width, height), "\n")
	case chatModel.sessionChoice.open:
		return strings.Join(chatModel.sessionsLines(width, height), "\n")
	case chatModel.mcpView.open:
		return strings.Join(chatModel.mcpLines(width, height), "\n")
	case chatModel.forgesView.open:
		return strings.Join(chatModel.forgesLines(width, height), "\n")
	}
	return chatModel.chatView()
}

func (chatModel model) chatView() string {
	parts := []string{chatModel.viewport.View()}
	if prompt := chatModel.permissionView(); prompt != "" {
		parts = append(parts, prompt)
	}
	inputBox := inputBoxStyle
	if chatModel.inserting && !chatModel.paneHasKeys() {
		inputBox = focusedInputBoxStyle
	}
	parts = append(parts, "", inputBox.Width(chatModel.chatContentWidth()).Render(chatModel.inputView()))
	return chatMarginStyle.Render(strings.Join(parts, "\n"))
}

// inputView is the input, or in a subagent's view, which only the main
// agent can be messaged from, a note in its place.
func (chatModel model) inputView() string {
	if chatModel.agent == "" {
		return chatModel.input.View()
	}
	note := truncate(readOnlyNote, max(chatModel.chatContentWidth()-inputFrameWidth, 1))
	lines := make([]string, chatModel.input.Height())
	lines[0] = dimStyle.Render(note)
	return strings.Join(lines, "\n")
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
	if chatModel.agent != "" {
		left += " · agent " + chatModel.transcript.agentHandles()[chatModel.agent]
	}
	var rightParts []string
	if running := chatModel.transcript.runningAgents(); running > 0 {
		rightParts = append(rightParts, statusStyle.Render(fmt.Sprintf("%d %s running", running, plural(running, "agent", "agents"))))
	}
	if chatModel.turn > 0 {
		rightParts = append(rightParts, statusStyle.Render(fmt.Sprintf("turn %d", chatModel.turn)))
	}
	if contextUsage := chatModel.headerContext(); contextUsage != "" {
		rightParts = append(rightParts, contextUsage)
	}
	if state := chatModel.state(); state != "" {
		rightParts = append(rightParts, statusStyle.Render(state))
	}
	rightText := statusStyle.Render(" ") + strings.Join(rightParts, statusStyle.Render(" · "))
	rightWidth := lipgloss.Width(rightText)
	frameWidth := max(chatModel.width-2*headerMargin-headerIconWidth-1, inputFrameWidth+1)
	room := frameWidth - inputFrameWidth
	left = truncate(left, max(room-rightWidth-1, 10))
	gap := max(room-lipgloss.Width(left)-rightWidth, 1)
	line := headerStyle.Render(left) + strings.Repeat(" ", gap) + rightText
	frame := inputBoxStyle.Width(frameWidth).Render(line)
	header := headerMarginStyle.Render(lipgloss.JoinHorizontal(lipgloss.Top, headerIcon, " ", frame))
	return strings.Repeat(" ", lipgloss.Width(header)) + "\n" + header
}

// chatFrameWidth is a frame's width across the window, inside the margins.
func (chatModel model) chatFrameWidth() int {
	return max(chatModel.width-2*chatMargin, inputFrameWidth+1)
}

// state is the header's; while a turn runs, the chat's activity line shows
// what the agent does instead.
func (chatModel model) state() string {
	switch {
	case chatModel.stopped:
		return "stopped"
	case chatModel.shownQuestions() != nil:
		return "waiting for an answer"
	case len(chatModel.permissions) > 0:
		return "waiting for permission"
	case chatModel.busy:
		return ""
	}
	return "idle"
}

// activityView is the line at the main view's end while a turn runs,
// empty when none runs or a permission prompt waits.
func (chatModel model) activityView() string {
	if !chatModel.busy || chatModel.stopped || len(chatModel.permissions) > 0 || chatModel.agent != "" {
		return ""
	}
	activity := "working"
	if chatModel.thinking {
		activity = "thinking"
	}
	return chatModel.spinner.View() + " " + statusStyle.Render(activity)
}

// statusView lists the keys that do something right now, for the part
// that has focus.
func (chatModel model) statusView() string {
	margin := strings.Repeat(" ", chatMargin)
	if chatModel.confirmingQuit {
		return margin + statusBusyStyle.Render(chatModel.quitQuestion())
	}
	width := max(chatModel.width-2*chatMargin, 1)
	var keys []string
	switch {
	case chatModel.command.active:
		keys = []string{"tab complete", "enter run", "esc cancel"}
	case chatModel.reviewPage.open:
		keys = chatModel.reviewKeys()
	case chatModel.inserting && !chatModel.diffPane.review.composing:
		keys = []string{"esc normal mode", "enter newline", "ctrl+g editor"}
	case chatModel.usageOpen:
		keys = []string{"esc back"}
	case chatModel.modelChoice.open:
		keys = []string{"j/k select", "enter use", "esc back"}
	case chatModel.sessionChoice.open:
		keys = []string{"j/k select", "enter open", "esc back"}
	case chatModel.mcpView.open:
		keys = []string{"j/k select", "enter tools", "a sign in", "c reconnect", "r refresh", "esc back"}
		if signIn := chatModel.mcpView.signIn; signIn != nil {
			keys = []string{"enter reconnect", "esc back"}
			if signIn.AwaitsRedirect {
				keys = []string{"paste address", "enter submit", "esc back"}
			}
		}
	case chatModel.forgesView.open:
		keys = chatModel.forgesKeys()
	case chatModel.paneHasKeys():
		keys = chatModel.paneKeys()
	case chatModel.stopped:
		keys = []string{":q quit"}
	case chatModel.shownQuestions() != nil:
		keys = []string{chatModel.questionHint(chatModel.shownQuestions().Questions[chatModel.question.index])}
	case len(chatModel.permissions) > 0:
		keys = []string{"y allow", "n deny"}
		if chatModel.canInterrupt() {
			keys = append(keys, "ctrl+c interrupt")
		}
	case chatModel.agent != "":
		keys = []string{"j/k scroll", ": command"}
		if chatModel.interruptible() {
			keys = append(keys, "ctrl+c interrupt")
		}
		if chatModel.pane.open {
			keys = append(keys, "tab pane")
		}
	default:
		keys = []string{"i insert", "enter send", ": command"}
		if chatModel.interruptible() {
			keys = append(keys, "ctrl+c interrupt")
		}
		if chatModel.pane.open {
			keys = append(keys, "tab pane")
		}
		if !chatModel.viewport.AtBottom() {
			keys = append(keys, "j newest")
		}
		keys = append(keys, "ctrl+g editor")
	}
	left := chatModel.modeBadge() + " " + statusStyle.Render(strings.Join(keys, " · "))
	if chatModel.notice != "" {
		left = statusBusyStyle.Render(chatModel.notice) + statusStyle.Render(" · ") + left
	}
	if note := chatModel.reviewWaitingNote(); note != "" && chatModel.reviewPage.open {
		left = statusBusyStyle.Render(note) + statusStyle.Render(" · ") + left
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
		return margin + ansi.Truncate(left, width, "…")
	}
	right := strings.Join(rightParts, statusStyle.Render(" · "))
	left = ansi.Truncate(left, max(width-lipgloss.Width(right)-1, 1), "…")
	gap := max(width-lipgloss.Width(left)-lipgloss.Width(right), 1)
	return margin + left + strings.Repeat(" ", gap) + right + margin
}

func (chatModel model) quitQuestion() string {
	leave := "Quit"
	if chatModel.exit.Switch {
		leave = "Switch sessions"
	}
	if chatModel.busy {
		return "A turn is running. " + leave + " and stop the agent? y/n"
	}
	noun := "background task"
	if !slices.ContainsFunc(chatModel.runningTasks, func(task domain.Task) bool { return task.Kind != domain.TaskSubagent }) {
		noun = "background agent"
	}
	count := len(chatModel.runningTasks)
	return fmt.Sprintf("%d %s running. %s and stop %s? y/n", count, plural(count, noun, noun+"s"), leave, plural(count, "it", "them"))
}

func (chatModel model) paneKeys() []string {
	switch chatModel.pane.tab {
	case changesTab:
		return chatModel.changesKeys()
	case agentsTab:
		showAll := "a all"
		if chatModel.agentFilter.showAll {
			showAll = "a active"
		}
		return []string{"j/k switch agent", "enter/esc close", "x remove inactive", showAll, chatModel.nextTabHint(), "shift+tab input"}
	}
	call := chatModel.selectedCall()
	if chatModel.pane.fullscreen {
		keys := []string{"j/k select", "pgup/pgdown scroll"}
		if call != nil && call.kind() == domain.ToolCommand {
			keys = append(keys, "y copy")
		}
		return append(keys, "esc back")
	}
	keys := []string{"j/k select"}
	if call != nil && chatModel.agent == "" && chatModel.calls.changedFiles(call.called.ID) {
		keys = append(keys, "d changes")
	}
	keys = append(keys, "f changed only")
	if chatModel.pane.changedOnly {
		keys[len(keys)-1] = "f all calls"
	}
	if chatModel.agent == "" {
		keys = append(keys, "s with subagents")
		if chatModel.pane.subagentCalls {
			keys[len(keys)-1] = "s main agent only"
		}
	}
	switch {
	case call != nil && call.isSubagent():
		keys = append(keys, "enter open agent")
	default:
		keys = append(keys, "enter full screen")
	}
	if call != nil {
		if call.isSubagent() && len(call.subagentCalls) > 0 {
			keys = append(keys, "l/h expand/collapse")
		}
		if call.kind() == domain.ToolCommand {
			keys = append(keys, "y copy")
		}
	}
	return append(keys, "pgup/pgdown detail", chatModel.nextTabHint(), "shift+tab input", "esc close")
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
