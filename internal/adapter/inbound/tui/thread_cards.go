package tui

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// renderCommentLine shows a comment to the agent collapsed to a line; a
// click opens its thread.
func (transcript *transcript) renderCommentLine(comment domain.ReviewComment, width int) string {
	if comment.ReplyTo != "" {
		location := ""
		if thread, known := transcript.findThread(comment.ReplyTo); known {
			location = " " + threadLocation(thread)
		}
		return cardLine("↳", "you → "+comment.ReplyTo, location, comment.Body, width)
	}
	label := comment.ID
	if label == "" {
		label = "comment"
	}
	return cardLine("●", label, " "+threadLocation(domain.AgentThread{Comment: &comment, Repo: comment.Repo, Path: comment.Path}), comment.Body, width)
}

// renderThreadLine shows the agent's message in a thread as a line.
func (transcript *transcript) renderThreadLine(entry domain.ChatEntry, width int) string {
	location := func(threadID string) string {
		if thread, known := transcript.findThread(threadID); known {
			return " " + threadLocation(thread)
		}
		return ""
	}
	switch entry := entry.(type) {
	case domain.ThreadReplied:
		label := "agent → " + entry.ThreadID
		if entry.FromChat {
			label += " (from the chat)"
		}
		return cardLine("↳", label, location(entry.ThreadID), entry.Body, width)
	case domain.ThreadOpened:
		return cardLine("◆", "agent opened "+entry.ThreadID, location(entry.ThreadID), entry.Body, width)
	case domain.ThreadResolved:
		return cardLine("✓", "agent resolved "+entry.ThreadID, location(entry.ThreadID), "", width)
	}
	return ""
}

func (transcript *transcript) findThread(threadID string) (domain.AgentThread, bool) {
	if transcript.threads == nil {
		return domain.AgentThread{}, false
	}
	return transcript.threads.Find(threadID)
}

func cardLine(marker, label, location, body string, width int) string {
	line := cardTitleStyle.Render(marker+" "+label) + dimStyle.Render(location)
	if text := firstLine(body); text != "" {
		line += dimStyle.Render(" · ") + text
	}
	return fitLine(line, max(width, 1))
}

// threadAtLine is the thread a collapsed line of the item opens.
func threadAtLine(clicked item, line int) string {
	switch clicked.kind {
	case commentsItem:
		if line < 0 || line >= len(clicked.comments) {
			return ""
		}
		if comment := clicked.comments[line]; comment.ReplyTo != "" {
			return comment.ReplyTo
		}
		return clicked.comments[line].ID
	case threadItem:
		switch entry := clicked.thread.(type) {
		case domain.ThreadReplied:
			return entry.ThreadID
		case domain.ThreadOpened:
			return entry.ThreadID
		case domain.ThreadResolved:
			return entry.ThreadID
		}
	}
	return ""
}

// lineInItem is the line of the item a viewport row shows.
func (chatModel model) lineInItem(itemIndex, viewportRow int) int {
	if itemIndex < 0 || itemIndex >= len(chatModel.itemStarts) {
		return -1
	}
	return chatModel.viewport.YOffset() + viewportRow - chatModel.itemStarts[itemIndex]
}

// clickInItem opens what a click on a line of an item points to: a
// comment's thread, or a citation in a reply.
func (chatModel *model) clickInItem(itemIndex, line, column int) (tea.Cmd, bool) {
	items := chatModel.transcript.viewItems(chatModel.agent)
	if itemIndex < 0 || itemIndex >= len(items) {
		return nil, false
	}
	clicked := items[itemIndex]
	if threadID := threadAtLine(clicked, line); threadID != "" {
		return chatModel.showThread(threadID), true
	}
	if clicked.kind != replyItem || line < 0 {
		return nil, false
	}
	lines := strings.Split(clicked.rendered, "\n")
	if line >= len(lines) {
		return nil, false
	}
	citation, found := citationAt(ansi.Strip(lines[line]), column)
	if !found {
		return nil, false
	}
	return chatModel.openCitation(citation), true
}

// citationPattern finds path:line and path:first-last, the path with an
// extension.
var citationPattern = regexp.MustCompile(`[\w.@+~-]*(?:/[\w.@+~-]+)*\.[A-Za-z0-9]+:\d+(?:[-–]\d+)?`)

type citation struct {
	path string
	line int
}

func parseCitation(text string) (citation, bool) {
	separator := strings.LastIndex(text, ":")
	if separator <= 0 {
		return citation{}, false
	}
	lines := strings.FieldsFunc(text[separator+1:], func(character rune) bool { return character == '-' || character == '–' })
	if len(lines) == 0 {
		return citation{}, false
	}
	line, err := strconv.Atoi(lines[0])
	if err != nil || line < 1 {
		return citation{}, false
	}
	return citation{path: text[:separator], line: line}, true
}

// citationAt is the citation the plain line shows at column, a cell index.
func citationAt(plain string, column int) (citation, bool) {
	for _, match := range citationPattern.FindAllStringIndex(plain, -1) {
		start, end := ansi.StringWidth(plain[:match[0]]), ansi.StringWidth(plain[:match[1]])
		if column >= start && column < end {
			return parseCitation(plain[match[0]:match[1]])
		}
	}
	return citation{}, false
}

// underlineCitations marks the citations of rendered markdown as links.
func underlineCitations(rendered string) string {
	lines := strings.Split(rendered, "\n")
	for index, line := range lines {
		plain := ansi.Strip(line)
		matches := citationPattern.FindAllStringIndex(plain, -1)
		if len(matches) == 0 {
			continue
		}
		var marked strings.Builder
		cell := 0
		for _, match := range matches {
			start, end := ansi.StringWidth(plain[:match[0]]), ansi.StringWidth(plain[:match[1]])
			marked.WriteString(ansi.Cut(line, cell, start))
			marked.WriteString("\x1b[4m" + ansi.Cut(line, start, end) + "\x1b[24m")
			cell = end
		}
		marked.WriteString(ansi.Cut(line, cell, ansi.StringWidth(plain)))
		lines[index] = marked.String()
	}
	return strings.Join(lines, "\n")
}

// citedFile finds the workspace repo and the path in it a citation names:
// relative to where the agent runs, to the workspace, or absolute.
func citedFile(workspace domain.Workspace, cited string) (repo, path string, found bool) {
	var candidates []string
	if filepath.IsAbs(cited) {
		candidates = []string{cited}
	} else {
		candidates = []string{filepath.Join(workspace.AgentDir, cited), filepath.Join(workspace.Root, cited)}
	}
	for _, candidate := range candidates {
		for _, workspaceRepo := range workspace.Repos {
			relative, err := filepath.Rel(workspaceRepo.Path, candidate)
			if err == nil && relative != "." && !strings.HasPrefix(relative, "..") {
				return workspaceRepo.Name, filepath.ToSlash(relative), true
			}
		}
	}
	return "", "", false
}

// openCitation shows the cited line in the Changes tab: among the latest
// turn's changes, else among all of the agent's.
func (chatModel *model) openCitation(cited citation) tea.Cmd {
	workspace := chatModel.chat.Workspace()
	if workspace.AgentDir == "" {
		workspace.AgentDir = workspace.Root
	}
	repo, path, found := citedFile(workspace, cited.path)
	if !found {
		chatModel.notice = cited.path + " is in no repo of the workspace"
		return nil
	}
	jump := threadJump{repo: repo, path: path, line: cited.line, fallback: &changesScope{kind: port.ScopeAgent}}
	return chatModel.openChangesAt(latestTurnScope(), jump)
}
