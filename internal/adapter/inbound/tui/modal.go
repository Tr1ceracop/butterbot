package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// commandLine is what follows the ":" while a command is typed. typed is
// the user's own text, which tab completion cycles from; choice is the
// completion shown, -1 for the typed text.
type commandLine struct {
	active bool
	text   string
	typed  string
	choice int
}

// commandNames are the commands, in the order completion offers them.
var commandNames = []string{"agents", "agent", "changes", "review", "tooluse", "usage", "models", "model", "sessions", "session", "mcps", "forges", "mouse", "quit", "q"}

// completions are the whole command lines that complete text: commands,
// then an agent's handle or a mode as their argument.
func (chatModel model) completions(text string) []string {
	name, argument, hasArgument := strings.Cut(text, " ")
	if !hasArgument {
		var matches []string
		for _, command := range commandNames {
			if strings.HasPrefix(command, name) {
				matches = append(matches, command)
			}
		}
		return matches
	}
	var arguments []string
	switch name {
	case "agent":
		for _, row := range chatModel.transcript.agentRows() {
			arguments = append(arguments, row.handle)
		}
	case "mouse":
		arguments = []string{"on", "off"}
	case "model":
		arguments = chatModel.modelCompletions()
	case "session":
		arguments = chatModel.sessionCompletions()
	case "mcps":
		arguments = []string{"reload"}
	case "review":
		arguments = chatModel.reviewRepoCompletions()
	}
	var matches []string
	for _, candidate := range arguments {
		if strings.HasPrefix(candidate, argument) {
			matches = append(matches, name+" "+candidate)
		}
	}
	return matches
}

// ghost is the grey rest of the first completion longer than the text.
func (chatModel model) ghost() string {
	text := chatModel.command.text
	for _, completion := range chatModel.completions(text) {
		if len(completion) > len(text) {
			return completion[len(text):]
		}
	}
	return ""
}

// openCommandLine also loads the models and sessions, for :model's and
// :session's completion.
func (chatModel *model) openCommandLine() tea.Cmd {
	chatModel.command = commandLine{active: true, choice: -1}
	var loadSessions tea.Cmd
	if !chatModel.sessionChoice.loaded {
		loadSessions = chatModel.loadSessions()
	}
	return tea.Batch(chatModel.loadModels(), loadSessions)
}

// handleCommandKey edits the command line: tab cycles through the
// completions of what was typed, enter runs the line, esc drops it.
func (chatModel *model) handleCommandKey(msg tea.KeyPressMsg) tea.Cmd {
	line := &chatModel.command
	switch msg.String() {
	case "esc":
		*line = commandLine{}
	case "enter":
		text := strings.TrimSpace(line.text)
		*line = commandLine{}
		return chatModel.runCommand(text)
	case "tab", "shift+tab":
		completions := chatModel.completions(line.typed)
		if len(completions) == 0 {
			return nil
		}
		// Positions 0..n-1 are the completions, n the typed text.
		current := line.choice
		if current < 0 {
			current = len(completions)
		}
		step := 1
		if msg.String() == "shift+tab" {
			step = len(completions)
		}
		next := (current + step) % (len(completions) + 1)
		if next == len(completions) {
			line.choice, line.text = -1, line.typed
		} else {
			line.choice, line.text = next, completions[next]
		}
	case "backspace":
		if line.text == "" {
			*line = commandLine{}
			return nil
		}
		runes := []rune(line.text)
		line.text = string(runes[:len(runes)-1])
		line.typed, line.choice = line.text, -1
	case "ctrl+u":
		line.text, line.typed, line.choice = "", "", -1
	default:
		if msg.Text != "" {
			line.text += msg.Text
			line.typed, line.choice = line.text, -1
		}
	}
	return nil
}

// runCommand runs a command line without its ":".
func (chatModel *model) runCommand(text string) tea.Cmd {
	name, argument, _ := strings.Cut(text, " ")
	argument = strings.TrimSpace(argument)
	switch name {
	case "":
	case "q", "quit":
		return chatModel.quit()
	case "agents":
		chatModel.closeViews()
		if !chatModel.openAgentsTab() {
			chatModel.notice = "no subagents yet"
			return nil
		}
		chatModel.layout(true)
	case "usage":
		chatModel.closeViews()
		chatModel.openUsage()
	case "models":
		return chatModel.openModels()
	case "model":
		if argument == "" {
			return chatModel.openModels()
		}
		return chatModel.setModel(argument)
	case "sessions":
		return chatModel.openSessions()
	case "review":
		return chatModel.startReview(argument)
	case "mcps":
		return chatModel.runMCPCommand(argument)
	case "forges":
		return chatModel.openForges()
	case "session":
		if argument == "" {
			return chatModel.openSessions()
		}
		return chatModel.findSession(argument)
	case "agent":
		agentID, known := chatModel.transcript.agentByHandle(argument)
		if !known {
			chatModel.notice = "no agent " + argument + ": :agents lists them"
			return nil
		}
		chatModel.closeViews()
		chatModel.openAgent(agentID)
	case "changes", "tooluse":
		chatModel.closeViews()
		tab := toolsTab
		if name == "changes" {
			tab = changesTab
		}
		chatModel.openPane(tab)
		if tab == changesTab && !chatModel.diffPane.review.active() {
			chatModel.diffPane.scope = latestTurnScope()
		}
		chatModel.layout(true)
	case "mouse":
		switch argument {
		case "on":
			chatModel.mouse = true
		case "off":
			chatModel.mouse = false
			chatModel.splitDrag = splitDrag{}
		default:
			chatModel.notice = ":mouse on or :mouse off"
		}
	default:
		chatModel.notice = "unknown command: " + name
	}
	return nil
}

// quit asks first while a turn or background tasks run.
func (chatModel *model) quit() tea.Cmd {
	if !chatModel.stopped && (chatModel.busy || len(chatModel.runningTasks) > 0) {
		chatModel.confirmingQuit = true
		return nil
	}
	return tea.Quit
}

// commandLineView is the command line, framed like the input, below the
// header and inside the chat's margins.
func (chatModel model) commandLineView() string {
	frameWidth := chatModel.chatFrameWidth()
	room := frameWidth - inputFrameWidth
	prompt := colonStyle.Render(":") + " "
	text := chatModel.command.text
	cursor, rest := " ", ""
	if ghostRunes := []rune(chatModel.ghost()); len(ghostRunes) > 0 {
		cursor, rest = string(ghostRunes[0]), string(ghostRunes[1:])
	}
	used := lipgloss.Width(prompt) + lipgloss.Width(text) + 1
	line := prompt + text + ghostStyle.Reverse(true).Render(cursor)
	if rest != "" {
		line += ghostStyle.Render(truncate(rest, max(room-used, 1)))
	}
	box := commandBoxStyle.Width(frameWidth).Render(line)
	return chatMarginStyle.Render(box)
}

func (chatModel model) commandLineHeight() int {
	if chatModel.command.active {
		// The text line and the frame's borders.
		return 3
	}
	return 0
}

// modeBadge names the mode the keys work in.
func (chatModel model) modeBadge() string {
	switch {
	case chatModel.command.active:
		return commandModeStyle.Render(" COMMAND ")
	case chatModel.inserting, chatModel.forgesView.open && chatModel.forgesView.form != nil:
		return insertModeStyle.Render(" INSERT ")
	case chatModel.scrolling:
		return normalModeStyle.Render(" SCROLL ")
	}
	return normalModeStyle.Render(" NORMAL ")
}

// editNormal applies a normal-mode key to an editor: moves, deletes, and
// the keys that start inserting. pending holds the first key of "dd" and
// "gg". It reports whether the key was one of these and whether inserting
// starts.
func editNormal(editor *textarea.Model, pending *string, keystroke string) (handled, insert bool) {
	if *pending != "" {
		first := *pending
		*pending = ""
		switch first + keystroke {
		case "dd":
			deleteLine(editor)
			return true, false
		case "gg":
			editor.MoveToBegin()
			return true, false
		}
	}
	switch keystroke {
	case "d", "g":
		*pending = keystroke
	case "i":
		return true, true
	case "a":
		if editor.Column() < lineLength(editor) {
			editor.SetCursorColumn(editor.Column() + 1)
		}
		return true, true
	case "I":
		editor.CursorStart()
		return true, true
	case "A":
		editor.CursorEnd()
		return true, true
	case "o":
		editor.CursorEnd()
		editor.InsertRune('\n')
		return true, true
	case "O":
		editor.CursorStart()
		editor.InsertRune('\n')
		editor.CursorUp()
		return true, true
	case "h", "left":
		editor.SetCursorColumn(max(editor.Column()-1, 0))
	case "l", "right":
		editor.SetCursorColumn(min(editor.Column()+1, max(lineLength(editor)-1, 0)))
	case "0", "home":
		editor.CursorStart()
	case "$", "end":
		editor.CursorEnd()
	case "w":
		wordForward(editor)
	case "b":
		wordBackward(editor)
	case "x", "delete":
		if editor.Column() < lineLength(editor) {
			sendKey(editor, tea.KeyPressMsg{Code: tea.KeyDelete})
		}
	case "D":
		sendKey(editor, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	case "G":
		editor.MoveToEnd()
		editor.CursorStart()
	case "j", "down":
		editor.CursorDown()
	case "k", "up":
		editor.CursorUp()
	default:
		return false, false
	}
	return true, false
}

func currentLine(editor *textarea.Model) []rune {
	lines := strings.Split(editor.Value(), "\n")
	if row := editor.Line(); row < len(lines) {
		return []rune(lines[row])
	}
	return nil
}

func isSpace(character rune) bool {
	return character == ' ' || character == '\t'
}

// wordForward moves to the next word's start, as vim's w, going on to the
// next line at the end of one.
func wordForward(editor *textarea.Model) {
	line := currentLine(editor)
	column := editor.Column()
	for column < len(line) && !isSpace(line[column]) {
		column++
	}
	for column < len(line) && isSpace(line[column]) {
		column++
	}
	if column >= len(line) && editor.Line() < editor.LineCount()-1 {
		editor.CursorDown()
		editor.CursorStart()
		return
	}
	editor.SetCursorColumn(column)
}

// wordBackward moves to the start of the word before, as vim's b.
func wordBackward(editor *textarea.Model) {
	column := editor.Column()
	if column == 0 && editor.Line() > 0 {
		editor.CursorUp()
		editor.CursorEnd()
		column = editor.Column()
	}
	line := currentLine(editor)
	column = min(column, len(line))
	for column > 0 && isSpace(line[column-1]) {
		column--
	}
	for column > 0 && !isSpace(line[column-1]) {
		column--
	}
	editor.SetCursorColumn(column)
}

func sendKey(editor *textarea.Model, key tea.KeyPressMsg) {
	*editor, _ = editor.Update(key)
}

func lineLength(editor *textarea.Model) int {
	return len(currentLine(editor))
}

// deleteLine removes the cursor's line, leaving the cursor at the start of
// the line that takes its place.
func deleteLine(editor *textarea.Model) {
	lines := strings.Split(editor.Value(), "\n")
	row := editor.Line()
	if row >= len(lines) {
		return
	}
	lines = slices.Delete(lines, row, row+1)
	editor.SetValue(strings.Join(lines, "\n"))
	editor.MoveToBegin()
	for target := min(row, max(len(lines)-1, 0)); editor.Line() < target; {
		line, rowOffset := editor.Line(), editor.LineInfo().RowOffset
		editor.CursorDown()
		if editor.Line() == line && editor.LineInfo().RowOffset == rowOffset {
			break
		}
	}
	editor.CursorStart()
}

// atFirstRow tells whether the cursor is on the editor's top screen row.
func atFirstRow(editor *textarea.Model) bool {
	return editor.Line() == 0 && editor.LineInfo().RowOffset == 0
}
