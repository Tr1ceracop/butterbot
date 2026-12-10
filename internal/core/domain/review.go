package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var ErrInvalidSelection = errors.New("selection must be a non-empty range of the file's diff lines")

// ReviewComment is a remark on lines of a diff the user looked at.
type ReviewComment struct {
	// ID is assigned when the comment is sent; a reply has none.
	ID string
	// ReplyTo is the AgentThread a reply continues; a reply carries only
	// its Body.
	ReplyTo string
	Repo    string
	Path    string
	// Turn is the turn whose diff was shown; 0 for a diff of a tool call or
	// of an agent's changes.
	Turn int
	// Snapshot is the commit the diff's new side came from, so the comment
	// can later tell whether its lines changed.
	Snapshot string
	// Commits is the branch history the review page showed; zero for a
	// diff of the agent's changes.
	Commits CommitRange
	Excerpt []DiffLine
	Body    string
}

// CommitRange is a diff between two commits of a repo's history: From..To,
// or with Single the changes of the commit To alone, From being its parent.
type CommitRange struct {
	From   string
	To     string
	Single bool
}

// Lines flattens the file's hunks, the index space selections use.
func (diff FileDiff) Lines() []DiffLine {
	var lines []DiffLine
	for _, hunk := range diff.Hunks {
		lines = append(lines, hunk.Lines...)
	}
	return lines
}

// NewReviewComment comments on the diff lines from..to, both inclusive,
// counted as by FileDiff.Lines.
func NewReviewComment(file FileDiff, turn int, snapshot string, from, to int, body string) (ReviewComment, error) {
	lines := file.Lines()
	if from < 0 || to < from || to >= len(lines) {
		return ReviewComment{}, fmt.Errorf("lines %d-%d of %s: %w", from, to, file.Path(), ErrInvalidSelection)
	}
	return ReviewComment{
		Repo:     file.Repo,
		Path:     file.Path(),
		Turn:     turn,
		Snapshot: snapshot,
		Excerpt:  append([]DiffLine(nil), lines[from:to+1]...),
		Body:     body,
	}, nil
}

// LineRanges returns the commented lines in the new version of the file and,
// for removed lines, in the old one; an empty string means none.
func (comment ReviewComment) LineRanges() (newLines, removedLines string) {
	newFirst, newLast, oldFirst, oldLast := 0, 0, 0, 0
	for _, line := range comment.Excerpt {
		if line.Kind == LineRemoved {
			oldFirst, oldLast = extend(oldFirst, oldLast, line.OldNo)
		} else {
			newFirst, newLast = extend(newFirst, newLast, line.NewNo)
		}
	}
	return formatRange(newFirst, newLast), formatRange(oldFirst, oldLast)
}

func extend(first, last, number int) (int, int) {
	if first == 0 || number < first {
		first = number
	}
	return first, max(last, number)
}

func formatRange(first, last int) string {
	switch {
	case first == 0:
		return ""
	case first == last:
		return strconv.Itoa(first)
	}
	return strconv.Itoa(first) + "-" + strconv.Itoa(last)
}

// UserComments is a review sent as one message, with optional text.
type UserComments struct {
	Comments []ReviewComment
	Text     string
	At       time.Time
}

func (UserComments) chatEntry() {}

// ReviewPrompt tells the agent how to read the comments RenderForAgent produces.
const ReviewPrompt = `The user reviews changes in a diff viewer and can comment on specific lines. ` +
	`Such comments reach you as <review_comment> blocks:
- repo is the repository's directory in your working directory; file is relative to it.
- lines are line numbers in the new version of the file; removed_lines are line numbers of removed lines in the old version.
- turn is the message after which the user looked at your changes (absent, with neither commit nor range: the diff was of one tool call or of an agent's changes). The file may have changed since; read it if in doubt.
- after_turn instead of turn: the lines changed after that message and before the next one, e.g. by a background subagent or by the user.
- commit or range instead of turn: the user reviews the repo's branch, and the diff was of that commit's own changes or of the range base..head. Both are git commits of the repo: inspect them with git (git show, git diff); the worktree may differ.
- <hunk> holds the commented diff lines as "<marker> <line number> | <text>", marker '+' added, '-' removed, ' ' unchanged.
A <review_reply thread="…"> block is the user's answer in the thread of that comment, or of lines you annotated.
Address every comment specifically: answer questions about the lines and make the changes asked for. On a branch review, change files only when asked to.`

// RenderForAgent writes a review as the agent's message.
func RenderForAgent(comments []ReviewComment, text string) string {
	var message strings.Builder
	for index, comment := range comments {
		if index > 0 {
			message.WriteString("\n")
		}
		renderComment(&message, comment)
	}
	if text = strings.TrimSpace(text); text != "" {
		if len(comments) > 0 {
			message.WriteString("\n")
		}
		message.WriteString(text)
		message.WriteString("\n")
	}
	return message.String()
}

func renderComment(message *strings.Builder, comment ReviewComment) {
	if comment.ReplyTo != "" {
		message.WriteString("<review_reply")
		writeAttribute(message, "thread", comment.ReplyTo)
		message.WriteString(">\n")
		message.WriteString(strings.TrimSpace(comment.Body))
		message.WriteString("\n</review_reply>\n")
		return
	}
	message.WriteString("<review_comment")
	writeAttribute(message, "id", comment.ID)
	writeAttribute(message, "repo", comment.Repo)
	writeAttribute(message, "file", comment.Path)
	newLines, removedLines := comment.LineRanges()
	writeAttribute(message, "lines", newLines)
	writeAttribute(message, "removed_lines", removedLines)
	if comment.Turn > 0 {
		writeAttribute(message, "turn", strconv.Itoa(comment.Turn))
	}
	switch commits := comment.Commits; {
	case commits.Single:
		writeAttribute(message, "commit", commits.To)
	case commits.To != "":
		writeAttribute(message, "range", commits.From+".."+commits.To)
	}
	message.WriteString(">\n<hunk>\n")
	for _, line := range comment.Excerpt {
		marker, number := " ", line.NewNo
		switch line.Kind {
		case LineAdded:
			marker = "+"
		case LineRemoved:
			marker, number = "-", line.OldNo
		}
		fmt.Fprintf(message, "%s %d | %s\n", marker, number, line.Text)
	}
	message.WriteString("</hunk>\n")
	message.WriteString(strings.TrimSpace(comment.Body))
	message.WriteString("\n</review_comment>\n")
}

func writeAttribute(message *strings.Builder, name, value string) {
	if value == "" {
		return
	}
	escaped := strings.NewReplacer(`&`, "&amp;", `"`, "&quot;", `<`, "&lt;", `>`, "&gt;").Replace(value)
	fmt.Fprintf(message, ` %s="%s"`, name, escaped)
}
