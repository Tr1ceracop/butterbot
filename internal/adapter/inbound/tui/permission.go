package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

const permissionMaxLines = 12

// permissionKey names a request's preview in the changes cache, apart
// from the call ids there.
func permissionKey(request domain.PermissionRequested) string {
	return "permission:" + request.RequestID
}

// requestPermissionPreview renders the shown request's change through the
// diff filter once.
func (chatModel *model) requestPermissionPreview() tea.Cmd {
	if len(chatModel.permissions) == 0 {
		return nil
	}
	request := chatModel.permissions[0]
	key := permissionKey(request)
	if _, requested := chatModel.changes[key]; requested {
		return nil
	}
	change, known := inputChange(request.Action, chatModel.transcript.rootDir)
	if !known {
		return nil
	}
	chatModel.changes[key] = &renderedChange{pending: true}
	return renderChangeCmd(chatModel.ctx, chatModel.chat, key, change)
}

func (chatModel model) permissionView() string {
	if len(chatModel.permissions) == 0 {
		return ""
	}
	request := chatModel.permissions[0]
	boxWidth := max(chatModel.chatContentWidth(), 20)
	if questions := chatModel.shownQuestions(); questions != nil {
		// The box's border and padding take four cells.
		return promptStyle.Width(boxWidth).Render(strings.Join(chatModel.questionLines(questions, boxWidth-4), "\n"))
	}
	lines := []string{warningStyle.Bold(true).Render("Allow " + request.Tool + "?")}
	if request.Description != "" {
		lines = append(lines, request.Description)
	}
	// The box's border and padding take four cells.
	lines = append(lines, chatModel.permissionPreview(request, boxWidth-4)...)
	hint := "y allow · n deny"
	if waiting := len(chatModel.permissions) - 1; waiting > 0 {
		hint += fmt.Sprintf(" · %d more waiting", waiting)
	}
	lines = append(lines, dimStyle.Render(hint))
	return promptStyle.Width(boxWidth).Render(strings.Join(lines, "\n"))
}

// permissionPreview shows what a request would do: a file change as the
// diff filter renders it, plain while that is pending or failed; other
// tools' input as key/values.
func (chatModel model) permissionPreview(request domain.PermissionRequested, width int) []string {
	change, isChange := inputChange(request.Action, chatModel.transcript.rootDir)
	if !isChange {
		var lines []string
		for _, key := range slices.Sorted(maps.Keys(request.Input)) {
			lines = append(lines, dimStyle.Render(key+": ")+fmt.Sprint(request.Input[key]))
		}
		return capLines(lines, permissionMaxLines)
	}
	lines := []string{toolStyle.Render(truncate(change.Path, width))}
	rendered := chatModel.changes[permissionKey(request)]
	diffLines, ready := rendered.lines(width)
	if !ready {
		if rendered != nil && rendered.err != nil {
			lines = append(lines, dimStyle.Render(truncate("diff filter: "+rendered.err.Error(), width)))
		}
		diffLines = plainChangeLines(change, width)
	}
	return capLines(append(lines, diffLines...), permissionMaxLines)
}

// capLines keeps at most maxLines, the last one saying how many are left out.
func capLines(lines []string, maxLines int) []string {
	if len(lines) <= maxLines {
		return lines
	}
	hidden := len(lines) - maxLines + 1
	return append(lines[:maxLines-1:maxLines-1], dimStyle.Render(fmt.Sprintf("… %d more lines", hidden)))
}
