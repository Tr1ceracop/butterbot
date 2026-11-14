package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// renderedChange is an edit or write call's diff through the host's diff
// filter; pending until changeRenderedMsg arrives.
type renderedChange struct {
	pending bool
	diff    domain.RenderedDiff
	err     error
}

type changeRenderedMsg struct {
	callID string
	diff   domain.RenderedDiff
	err    error
}

// hasChange reports whether the call's change is known: reported by the
// agent, or asked for in the call's input.
func hasChange(call *toolCall) bool {
	_, known := changeOf(call, "")
	return known
}

// changeOf rebuilds the call's change: from the patch the agent reported,
// else from the call's input, e.g. for a denied call.
func changeOf(call *toolCall, rootDir string) (domain.FileChange, bool) {
	if call.finished != nil && call.finished.Edit != nil {
		edit := call.finished.Edit
		change := domain.FileChange{Path: relativePath(edit.Path, rootDir), Created: edit.Created}
		change.Before, change.After = sidesOf(edit.Hunks)
		return change, true
	}
	return inputChange(call.called.Action, rootDir)
}

// inputChange is the change an edit or write asks for. Several edits show
// their old and new texts one after another, not the whole file.
func inputChange(action domain.ToolAction, rootDir string) (domain.FileChange, bool) {
	proposed := action.Change
	if action.Path == "" || proposed == nil {
		return domain.FileChange{}, false
	}
	change := domain.FileChange{Path: relativePath(action.Path, rootDir)}
	switch {
	case action.Kind == domain.ToolWrite:
		change.After = proposed.Content
		change.Created = true
		return change, true
	case action.Kind != domain.ToolEdit || len(proposed.Edits) == 0:
		return domain.FileChange{}, false
	case len(proposed.Edits) == 1:
		change.Before, change.After = endLine(proposed.Edits[0].Old), endLine(proposed.Edits[0].New)
		return change, true
	}
	var befores, afters []string
	for _, edit := range proposed.Edits {
		befores = append(befores, strings.TrimSuffix(edit.Old, "\n"))
		afters = append(afters, strings.TrimSuffix(edit.New, "\n"))
	}
	change.Before = strings.Join(befores, "\n") + "\n"
	change.After = strings.Join(afters, "\n") + "\n"
	return change, true
}

// endLine ends an edit's text with a newline: its strings are usually
// cut from inside a file, and the diff should not call them unterminated.
func endLine(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}

// sidesOf turns hunks into the two file versions, with blank lines where
// the hunks leave the file out, so the line numbers stay right.
func sidesOf(hunks []domain.Hunk) (string, string) {
	var before, after []string
	beforeEndsOpen, afterEndsOpen := false, false
	for _, hunk := range hunks {
		for len(before) < hunk.OldStart-1 {
			before = append(before, "")
		}
		for len(after) < hunk.NewStart-1 {
			after = append(after, "")
		}
		for _, line := range hunk.Lines {
			if line.Kind != domain.LineAdded {
				before = append(before, line.Text)
				beforeEndsOpen = line.NoNewlineAtEnd
			}
			if line.Kind != domain.LineRemoved {
				after = append(after, line.Text)
				afterEndsOpen = line.NoNewlineAtEnd
			}
		}
	}
	return joinLines(before, beforeEndsOpen), joinLines(after, afterEndsOpen)
}

func joinLines(lines []string, endsOpen bool) string {
	if len(lines) == 0 {
		return ""
	}
	joined := strings.Join(lines, "\n")
	if !endsOpen {
		joined += "\n"
	}
	return joined
}

func renderChangeCmd(ctx context.Context, chat port.ChatSession, callID string, change domain.FileChange) tea.Cmd {
	return func() tea.Msg {
		diff, err := chat.RenderChange(ctx, change)
		return changeRenderedMsg{callID: callID, diff: diff, err: err}
	}
}

// changeLines shows the change as the filter rendered it, or plain while
// that is pending or failed.
func changeLines(call *toolCall, rendered *renderedChange, rootDir string, width int) []string {
	if lines, ready := rendered.lines(width); ready {
		return lines
	}
	var lines []string
	if rendered != nil && rendered.err != nil {
		lines = append(lines, dimStyle.Render(truncate("diff filter: "+rendered.err.Error(), width)))
	}
	if call.finished != nil && call.finished.Edit != nil {
		for _, hunk := range call.finished.Edit.Hunks {
			header := fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
			lines = append(lines, toolStyle.Render(header))
			for _, line := range hunk.Lines {
				lines = append(lines, renderDiffLine(line, width))
			}
		}
		return lines
	}
	if change, known := changeOf(call, rootDir); known {
		lines = append(lines, plainChangeLines(change, width)...)
	}
	return lines
}

// lines is the filter's rendering without file headers; false while it
// is pending, failed or empty.
func (rendered *renderedChange) lines(width int) ([]string, bool) {
	if rendered == nil || rendered.pending || rendered.err != nil || len(rendered.diff.Rows) == 0 {
		return nil, false
	}
	var lines []string
	for _, row := range rendered.diff.Rows {
		if row.Kind == domain.RowFileHeader {
			continue
		}
		text := row.Colored
		if text == "" {
			text = row.Plain
		}
		lines = append(lines, fitLine(text, width))
	}
	return lines, true
}

func plainChangeLines(change domain.FileChange, width int) []string {
	var lines []string
	if !change.Created {
		for _, removed := range splitLines(change.Before) {
			lines = append(lines, removedStyle.Render(truncate("- "+removed, width)))
		}
	}
	for _, added := range splitLines(change.After) {
		lines = append(lines, addedStyle.Render(truncate("+ "+added, width)))
	}
	return lines
}
