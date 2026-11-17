package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

const declinedQuestionReason = "The user declined to answer."

// questionDialog answers the question call shown in the permission box,
// one question at a time. The cursor's row after the options is "Other",
// the user's own text.
type questionDialog struct {
	requestID string
	index     int
	cursor    int
	chosen    [][]bool
	ownText   []string
	typing    bool
}

// shownQuestions is the question call of the permission request shown, nil
// if the request is no question.
func (chatModel model) shownQuestions() *domain.QuestionCall {
	if len(chatModel.permissions) == 0 {
		return nil
	}
	questions := chatModel.permissions[0].Action.Question
	if questions == nil || len(questions.Questions) == 0 {
		return nil
	}
	return questions
}

// syncQuestion starts a fresh dialog when a new question call comes up.
func (chatModel *model) syncQuestion() {
	questions := chatModel.shownQuestions()
	if questions == nil {
		chatModel.question = questionDialog{}
		return
	}
	requestID := chatModel.permissions[0].RequestID
	if chatModel.question.requestID == requestID {
		return
	}
	dialog := questionDialog{requestID: requestID, ownText: make([]string, len(questions.Questions))}
	for _, question := range questions.Questions {
		dialog.chosen = append(dialog.chosen, make([]bool, len(question.Options)))
	}
	chatModel.question = dialog
}

func (chatModel *model) handleQuestionKey(msg tea.KeyPressMsg) {
	dialog := &chatModel.question
	question := chatModel.shownQuestions().Questions[dialog.index]
	keystroke := msg.String()
	if dialog.typing {
		chatModel.handleOwnTextKey(msg)
		return
	}
	otherRow := len(question.Options)
	switch keystroke {
	case "j", "down":
		dialog.cursor = min(dialog.cursor+1, otherRow)
	case "k", "up":
		dialog.cursor = max(dialog.cursor-1, 0)
	case "h", "left", "shift+tab":
		if dialog.index > 0 {
			dialog.index--
			dialog.cursor = 0
		}
	case "l", "right", "tab":
		if question.MultiSelect || dialog.answered(dialog.index) {
			chatModel.nextQuestion()
		}
	case " ", "space":
		chatModel.pick(question, false)
	case "enter":
		chatModel.pick(question, true)
	case "esc", "n":
		chatModel.answerQuestions(domain.PermissionDecision{Allow: false, Reason: declinedQuestionReason})
	default:
		if number := digit(keystroke); number >= 1 && number <= otherRow+1 {
			dialog.cursor = number - 1
			chatModel.pick(question, !question.MultiSelect)
		}
	}
}

// pick chooses the option under the cursor: for one choice it is the
// answer, a multi-select toggles it. confirm moves on to the next question;
// a multi-select may stay empty, claude accepts a question left unanswered.
func (chatModel *model) pick(question domain.Question, confirm bool) {
	dialog := &chatModel.question
	chosen := dialog.chosen[dialog.index]
	if dialog.cursor == len(question.Options) {
		dialog.typing = true
		return
	}
	if question.MultiSelect {
		if confirm {
			chatModel.nextQuestion()
		} else {
			chosen[dialog.cursor] = !chosen[dialog.cursor]
		}
		return
	}
	clear(chosen)
	dialog.ownText[dialog.index] = ""
	chosen[dialog.cursor] = true
	if confirm {
		chatModel.nextQuestion()
	}
}

func (chatModel *model) handleOwnTextKey(msg tea.KeyPressMsg) {
	dialog := &chatModel.question
	question := chatModel.shownQuestions().Questions[dialog.index]
	text := &dialog.ownText[dialog.index]
	switch msg.String() {
	case "esc":
		dialog.typing = false
	case "enter":
		dialog.typing = false
		*text = strings.TrimSpace(*text)
		if *text == "" {
			return
		}
		if !question.MultiSelect {
			clear(dialog.chosen[dialog.index])
		}
		chatModel.nextQuestion()
	case "backspace":
		runes := []rune(*text)
		if len(runes) > 0 {
			*text = string(runes[:len(runes)-1])
		}
	case "ctrl+u":
		*text = ""
	default:
		*text += msg.Text
	}
}

// nextQuestion moves on, or sends the answers after the last question.
func (chatModel *model) nextQuestion() {
	dialog := &chatModel.question
	questions := chatModel.shownQuestions().Questions
	if dialog.index < len(questions)-1 {
		dialog.index++
		dialog.cursor = 0
		return
	}
	answers := make([][]string, len(questions))
	for index, question := range questions {
		for option, chosen := range dialog.chosen[index] {
			if chosen {
				answers[index] = append(answers[index], question.Options[option].Label)
			}
		}
		if ownText := dialog.ownText[index]; ownText != "" {
			answers[index] = append(answers[index], ownText)
		}
	}
	chatModel.answerQuestions(domain.PermissionDecision{Allow: true, Answers: answers})
}

func (chatModel *model) answerQuestions(decision domain.PermissionDecision) {
	request := chatModel.permissions[0]
	chatModel.permissions = chatModel.permissions[1:]
	chatModel.syncQuestion()
	chatModel.report(chatModel.chat.AnswerPermission(chatModel.ctx, request.RequestID, decision))
}

func (dialog questionDialog) answered(index int) bool {
	if dialog.ownText[index] != "" {
		return true
	}
	for _, chosen := range dialog.chosen[index] {
		if chosen {
			return true
		}
	}
	return false
}

func digit(keystroke string) int {
	if len(keystroke) != 1 || keystroke[0] < '0' || keystroke[0] > '9' {
		return -1
	}
	return int(keystroke[0] - '0')
}

// questionLines are the question box's lines inside its border.
func (chatModel model) questionLines(questions *domain.QuestionCall, width int) []string {
	dialog := chatModel.question
	question := questions.Questions[dialog.index]
	title := "Question"
	if question.Header != "" {
		title = question.Header
	}
	if len(questions.Questions) > 1 {
		title += fmt.Sprintf(" · %d of %d", dialog.index+1, len(questions.Questions))
	}
	lines := []string{warningStyle.Bold(true).Render(title)}
	lines = append(lines, wrapText(question.Text, width)...)
	chosen := dialog.chosen[dialog.index]
	// Room for the cursor, a mark and the number: "› [x] 1. ".
	const labelIndent = 9
	for option, choice := range question.Options {
		label := toolStyle.Render(choice.Label)
		if chosen[option] {
			label = doneStyle.Bold(true).Render(choice.Label)
		}
		lines = append(lines, chatModel.optionPrefix(question, option, chosen[option])+truncate(label, width-labelIndent))
		for _, descriptionLine := range wrapText(choice.Description, max(width-labelIndent, 10)) {
			lines = append(lines, strings.Repeat(" ", labelIndent)+dimStyle.Render(descriptionLine))
		}
	}
	otherRow := len(question.Options)
	ownText := dialog.ownText[dialog.index]
	other := dimStyle.Render("Other…")
	switch {
	case dialog.typing:
		other = ownText + "▏"
	case ownText != "":
		other = doneStyle.Bold(true).Render(ownText)
	}
	lines = append(lines, chatModel.optionPrefix(question, otherRow, ownText != "")+truncate(other, width-labelIndent))
	return append(lines, dimStyle.Render(chatModel.questionHint(question)))
}

func (chatModel model) optionPrefix(question domain.Question, row int, chosen bool) string {
	cursor := "  "
	if row == chatModel.question.cursor {
		cursor = toolStyle.Bold(true).Render("›") + " "
	}
	mark := "( ) "
	switch {
	case question.MultiSelect && chosen:
		mark = "[x] "
	case question.MultiSelect:
		mark = "[ ] "
	case chosen:
		mark = "(•) "
	}
	return cursor + mark + fmt.Sprintf("%d. ", row+1)
}

func (chatModel model) questionHint(question domain.Question) string {
	if chatModel.question.typing {
		return "enter done · esc back"
	}
	keys := []string{"j/k move", "enter choose"}
	if question.MultiSelect {
		keys = []string{"j/k move", "space toggle", "enter next"}
	}
	if len(chatModel.shownQuestions().Questions) > 1 {
		keys = append(keys, "h/l question")
	}
	keys = append(keys, "esc decline")
	if waiting := len(chatModel.permissions) - 1; waiting > 0 {
		keys = append(keys, fmt.Sprintf("%d more waiting", waiting))
	}
	return strings.Join(keys, " · ")
}
