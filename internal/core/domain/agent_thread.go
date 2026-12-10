package domain

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

var ErrInvalidLines = errors.New(`lines must be a line number or a range "first-last"`)

// AgentThread is a discussion with the agent on lines of a file: one the
// user opened with a review comment, or one the agent opened on lines it
// annotated.
type AgentThread struct {
	ID string
	// Comment opened the thread; nil for one the agent opened.
	Comment *ReviewComment
	Repo    string
	Path    string
	// FirstLine..LastLine are the annotated lines in the new version of the
	// file; zero for a comment's thread, whose lines are its excerpt.
	FirstLine int
	LastLine  int
	Messages  []ThreadMessage
	Resolved  bool
}

// ByAgent tells a thread the agent opened.
func (thread AgentThread) ByAgent() bool {
	return thread.Comment == nil
}

// Answered tells whether the agent's message is the thread's last.
func (thread AgentThread) Answered() bool {
	return len(thread.Messages) > 0 && thread.Messages[len(thread.Messages)-1].Author == AuthorAgent
}

type ThreadAuthor string

const (
	AuthorUser  ThreadAuthor = "user"
	AuthorAgent ThreadAuthor = "agent"
)

type ThreadMessage struct {
	Author ThreadAuthor
	Body   string
	At     time.Time
	// FromChat: the agent answered in the chat instead of the thread, and
	// its answer was taken from there.
	FromChat bool
}

// ThreadOpened logs a thread the agent opened on lines it annotated.
type ThreadOpened struct {
	ThreadID  string
	Repo      string
	Path      string
	FirstLine int
	LastLine  int
	Body      string
	ToolUseID string
	At        time.Time
}

// ThreadReplied logs the agent's reply in a thread.
type ThreadReplied struct {
	ThreadID  string
	Body      string
	ToolUseID string
	FromChat  bool
	At        time.Time
}

// ThreadResolved logs the agent marking a thread resolved; a reply of the
// user opens it again.
type ThreadResolved struct {
	ThreadID  string
	ToolUseID string
	At        time.Time
}

func (ThreadOpened) chatEntry()   {}
func (ThreadReplied) chatEntry()  {}
func (ThreadResolved) chatEntry() {}

// AgentThreads collects a session's threads from its log.
type AgentThreads struct {
	threads []*AgentThread
	byID    map[string]*AgentThread
	opened  int
}

func NewAgentThreads(entries []ChatEntry) *AgentThreads {
	threads := &AgentThreads{byID: map[string]*AgentThread{}}
	for _, entry := range entries {
		threads.Add(entry)
	}
	return threads
}

func (threads *AgentThreads) Add(entry ChatEntry) {
	switch entry := entry.(type) {
	case UserComments:
		for _, comment := range entry.Comments {
			threads.addComment(comment, entry.At)
		}
	case ThreadOpened:
		threads.opened++
		thread := &AgentThread{
			ID: entry.ThreadID, Repo: entry.Repo, Path: entry.Path, FirstLine: entry.FirstLine, LastLine: entry.LastLine,
			Messages: []ThreadMessage{{Author: AuthorAgent, Body: entry.Body, At: entry.At}},
		}
		threads.threads = append(threads.threads, thread)
		threads.byID[thread.ID] = thread
	case ThreadReplied:
		if thread, known := threads.byID[entry.ThreadID]; known {
			thread.Messages = append(thread.Messages, ThreadMessage{Author: AuthorAgent, Body: entry.Body, At: entry.At, FromChat: entry.FromChat})
		}
	case ThreadResolved:
		if thread, known := threads.byID[entry.ThreadID]; known {
			thread.Resolved = true
		}
	}
}

func (threads *AgentThreads) addComment(comment ReviewComment, at time.Time) {
	if comment.ReplyTo != "" {
		if thread, known := threads.byID[comment.ReplyTo]; known {
			thread.Messages = append(thread.Messages, ThreadMessage{Author: AuthorUser, Body: comment.Body, At: at})
			thread.Resolved = false
		}
		return
	}
	if comment.ID == "" {
		return
	}
	opening := comment
	thread := &AgentThread{
		ID: comment.ID, Comment: &opening, Repo: comment.Repo, Path: comment.Path,
		Messages: []ThreadMessage{{Author: AuthorUser, Body: comment.Body, At: at}},
	}
	threads.threads = append(threads.threads, thread)
	threads.byID[thread.ID] = thread
}

func (threads *AgentThreads) Find(threadID string) (AgentThread, bool) {
	thread, known := threads.byID[threadID]
	if !known {
		return AgentThread{}, false
	}
	return thread.clone(), true
}

// List is the threads in the order they were opened.
func (threads *AgentThreads) List() []AgentThread {
	list := make([]AgentThread, 0, len(threads.threads))
	for _, thread := range threads.threads {
		list = append(list, thread.clone())
	}
	return list
}

// NextOpenedID names the next thread the agent opens: a1, a2, …
func (threads *AgentThreads) NextOpenedID() string {
	return "a" + strconv.Itoa(threads.opened+1)
}

func (thread *AgentThread) clone() AgentThread {
	copied := *thread
	copied.Messages = slices.Clone(thread.Messages)
	return copied
}

// ParseLines reads "12" or "12-15" as the first and last line.
func ParseLines(lines string) (first, last int, err error) {
	firstText, lastText, isRange := strings.Cut(strings.TrimSpace(lines), "-")
	first, err = strconv.Atoi(strings.TrimSpace(firstText))
	if err != nil {
		return 0, 0, fmt.Errorf("%q: %w", lines, ErrInvalidLines)
	}
	last = first
	if isRange {
		if last, err = strconv.Atoi(strings.TrimSpace(lastText)); err != nil {
			return 0, 0, fmt.Errorf("%q: %w", lines, ErrInvalidLines)
		}
	}
	if first < 1 || last < first {
		return 0, 0, fmt.Errorf("%q: %w", lines, ErrInvalidLines)
	}
	return first, last, nil
}

type ReviewCallKind string

const (
	ReviewReply    ReviewCallKind = "reply"
	ReviewAnnotate ReviewCallKind = "annotate"
	ReviewResolve  ReviewCallKind = "resolve"
)

// ReviewCall is the agent's call of a review tool butterbot offers it.
// ThreadID is set for a reply or resolve, Repo, Path and Lines for an
// annotation, Body for a reply or annotation.
type ReviewCall struct {
	Kind     ReviewCallKind
	ThreadID string
	Repo     string
	Path     string
	Lines    string
	Body     string
}

// ReviewToolAnswer is what the agent hears back from a review tool.
type ReviewToolAnswer struct {
	Text    string
	IsError bool
}

// ReviewToolsPrompt tells an agent with the ReviewTools capability how to
// answer in threads; the adapter names the tools as the agent sees them.
func ReviewToolsPrompt(replyTool, annotateTool, resolveTool string) string {
	return `Review comments are threads on their lines, shown next to the diff. ` +
		`Answer every <review_comment> and <review_reply> with the tool ` + replyTool + `(id, body), using the comment's id (for a <review_reply> its thread attribute), instead of answering it in the chat; ` +
		`keep a reply to what that comment needs. ` +
		`To point the user at lines on your own, open a thread with ` + annotateTool + `(repo, path, lines, note), lines as "12" or "12-15" in the file's current version. ` +
		`Once a thread's point is settled, mark it with ` + resolveTool + `(id). ` +
		`These tools are deferred: load them with ToolSearch ("select:` + replyTool + `,` + annotateTool + `,` + resolveTool + `") before the first call. ` +
		`When you refer to code in the chat, cite it as path:line or path:first-last, path relative to your working directory.`
}
