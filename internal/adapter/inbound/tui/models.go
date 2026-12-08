package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// modelChoice is the :models list, shown instead of the chat, and the
// agent's models, which it and :model's completion share.
type modelChoice struct {
	open     bool
	selected int
	models   []domain.AgentModel
	loading  bool
	loadErr  string
	// current is the ID of the model switched to in this run, "" before.
	current string
}

type modelsLoadedMsg struct {
	models []domain.AgentModel
	err    error
}

type modelSetMsg struct {
	model domain.AgentModel
	err   error
}

// loadModels asks for the agent's models once; Models waits on the agent.
func (chatModel *model) loadModels() tea.Cmd {
	choice := &chatModel.modelChoice
	if !chatModel.chat.Capabilities().ModelChoice || choice.models != nil || choice.loading || chatModel.stopped {
		return nil
	}
	choice.loading, choice.loadErr = true, ""
	chat, ctx := chatModel.chat, chatModel.ctx
	return func() tea.Msg {
		models, err := chat.Models(ctx)
		return modelsLoadedMsg{models: models, err: err}
	}
}

func (chatModel *model) modelsLoaded(msg modelsLoadedMsg) {
	choice := &chatModel.modelChoice
	choice.loading = false
	if msg.err != nil {
		choice.loadErr = msg.err.Error()
		return
	}
	choice.models = msg.models
	if choice.models == nil {
		choice.models = []domain.AgentModel{}
	}
	if choice.open {
		choice.selected = max(chatModel.currentModelIndex(), 0)
	}
}

// setModel switches to the model a user names; SetModel waits on the agent.
func (chatModel *model) setModel(name string) tea.Cmd {
	if !chatModel.chat.Capabilities().ModelChoice {
		chatModel.notice = "the agent cannot switch models"
		return nil
	}
	if chatModel.stopped {
		chatModel.notice = "the agent stopped"
		return nil
	}
	chatModel.notice = "switching to " + name + "…"
	chat, ctx := chatModel.chat, chatModel.ctx
	return func() tea.Msg {
		chosen, err := chat.SetModel(ctx, name)
		return modelSetMsg{model: chosen, err: err}
	}
}

func (chatModel *model) modelSet(msg modelSetMsg) {
	if msg.err != nil {
		chatModel.notice = "model: " + msg.err.Error()
		return
	}
	chatModel.notice = "model: " + msg.model.Name
}

func (chatModel *model) modelChanged(changed domain.AgentModel) {
	chatModel.modelChoice.current = changed.ID
	chatModel.agentModel = changed.Name
}

// currentModelIndex is the model the agent uses in the list, -1 while
// unknown: the one switched to, else the first standing for the model the
// agent reported.
func (chatModel model) currentModelIndex() int {
	choice := chatModel.modelChoice
	if choice.current != "" {
		return slices.IndexFunc(choice.models, func(listed domain.AgentModel) bool { return listed.ID == choice.current })
	}
	if chatModel.agentModel == "" {
		return -1
	}
	return slices.IndexFunc(choice.models, func(listed domain.AgentModel) bool {
		return listed.Resolved != "" && strings.HasSuffix(listed.Resolved, chatModel.agentModel)
	})
}

func (chatModel *model) openModels() tea.Cmd {
	if !chatModel.chat.Capabilities().ModelChoice {
		chatModel.notice = "the agent cannot switch models"
		return nil
	}
	chatModel.closeViews()
	chatModel.modelChoice.open = true
	chatModel.modelChoice.selected = max(chatModel.currentModelIndex(), 0)
	chatModel.pane.focused = false
	return chatModel.loadModels()
}

// closeViews closes the views shown instead of the chat.
func (chatModel *model) closeViews() {
	chatModel.usageOpen = false
	chatModel.modelChoice.open = false
	chatModel.sessionChoice.open = false
	chatModel.mcpView.open = false
	chatModel.forgesView.open, chatModel.forgesView.form, chatModel.forgesView.deleting = false, nil, ""
	chatModel.closeReview()
}

func (chatModel *model) handleModelsKey(keystroke string) tea.Cmd {
	choice := &chatModel.modelChoice
	last := len(choice.models) - 1
	switch keystroke {
	case "j", "down":
		choice.selected = min(choice.selected+1, max(last, 0))
	case "k", "up":
		choice.selected = max(choice.selected-1, 0)
	case "g", "home":
		choice.selected = 0
	case "G", "end":
		choice.selected = max(last, 0)
	case "enter":
		if choice.selected > last {
			return nil
		}
		choice.open = false
		return chatModel.setModel(choice.models[choice.selected].ID)
	case "esc", "q":
		choice.open = false
	}
	return nil
}

// modelsLines draws :models as height lines of width cells.
func (chatModel model) modelsLines(width, height int) []string {
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	lines := chatModel.modelsContent(inner, height)
	for index := range lines {
		lines[index] = margin + fitLine(lines[index], inner) + margin
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) modelsContent(width, height int) []string {
	choice := chatModel.modelChoice
	title := lipgloss.NewStyle().Bold(true).Render("Models")
	if chatModel.agentModel != "" {
		title += dimStyle.Render(" · using " + chatModel.agentModel)
	}
	lines := []string{title, ""}
	switch {
	case choice.loadErr != "":
		return append(lines, errorStyle.Render(choice.loadErr))
	case choice.models == nil && chatModel.stopped:
		return append(lines, dimStyle.Render("the agent stopped"))
	case choice.models == nil:
		return append(lines, dimStyle.Render("loading…"))
	case len(choice.models) == 0:
		return append(lines, dimStyle.Render("the agent lists no models; :model <name> still tries"))
	}
	nameWidth := 0
	for _, listed := range choice.models {
		nameWidth = max(nameWidth, lipgloss.Width(listed.Name))
	}
	current := chatModel.currentModelIndex()
	listHeight := max(height-len(lines), 1)
	offset := max(choice.selected-listHeight+1, 0)
	for index := offset; index < min(len(choice.models), offset+listHeight); index++ {
		listed := choice.models[index]
		marker := "  "
		if index == current {
			marker = "▸ "
		}
		line := fmt.Sprintf("%s%-*s  %s", marker, nameWidth, listed.Name, listed.Description)
		if index == choice.selected {
			lines = append(lines, selectedStyle.Render(fitLine(line, width)))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s%-*s  ", marker, nameWidth, listed.Name)+dimStyle.Render(listed.Description))
	}
	return lines
}

// modelCompletions are the IDs and lower-case names :model completes to.
func (chatModel model) modelCompletions() []string {
	var names []string
	for _, listed := range chatModel.modelChoice.models {
		for _, name := range []string{listed.ID, strings.ToLower(listed.Name)} {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}
