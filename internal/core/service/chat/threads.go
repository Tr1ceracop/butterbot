package chat

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func (session *session) ReplyToThread(_ context.Context, threadID, body string) error {
	if strings.TrimSpace(body) == "" {
		return errors.New("empty reply")
	}
	session.mutex.Lock()
	thread, known := session.threads.Find(threadID)
	session.mutex.Unlock()
	if !known {
		return fmt.Errorf("no thread %q", threadID)
	}
	reply := domain.ReviewComment{ReplyTo: thread.ID, Repo: thread.Repo, Path: thread.Path, Body: body}
	session.post(sendCommand{message: message{comments: []domain.ReviewComment{reply}}})
	return nil
}

func (session *session) Threads() []domain.AgentThread {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	return session.threads.List()
}

// awaitAnswers notes the threads a taken message wrote in, which the turn
// should answer.
func (session *session) awaitAnswers(comments []domain.ReviewComment) {
	for _, comment := range comments {
		threadID := comment.ID
		if comment.ReplyTo != "" {
			threadID = comment.ReplyTo
		}
		if threadID != "" {
			session.awaiting[threadID] = true
		}
	}
}

// answerFromChat puts the turn's last reply into each thread the turn left
// unanswered, for an agent that answered in the chat instead.
func (session *session) answerFromChat() {
	defer clear(session.awaiting)
	if strings.TrimSpace(session.lastReply) == "" {
		return
	}
	for _, thread := range session.Threads() {
		if session.awaiting[thread.ID] && !thread.Answered() {
			session.log(domain.ThreadReplied{ThreadID: thread.ID, Body: session.lastReply, FromChat: true, At: session.dependencies.Now()})
		}
	}
}

func (session *session) reviewToolCalled(ctx context.Context, called domain.ReviewToolCalled) {
	answer := session.runReviewCall(called)
	if err := session.agent.AnswerReviewTool(ctx, called.CallID, answer); err != nil {
		session.warn("answering the agent's review tool call: " + err.Error())
	}
}

func (session *session) runReviewCall(called domain.ReviewToolCalled) domain.ReviewToolAnswer {
	call := called.Call
	now := session.dependencies.Now()
	failed := func(text string) domain.ReviewToolAnswer {
		return domain.ReviewToolAnswer{Text: text, IsError: true}
	}
	switch call.Kind {
	case domain.ReviewReply, domain.ReviewResolve:
		session.mutex.Lock()
		thread, known := session.threads.Find(call.ThreadID)
		session.mutex.Unlock()
		if !known {
			return failed(fmt.Sprintf("no review comment or thread %q", call.ThreadID))
		}
		if call.Kind == domain.ReviewResolve {
			session.log(domain.ThreadResolved{ThreadID: thread.ID, ToolUseID: called.ToolUseID, At: now})
			return domain.ReviewToolAnswer{Text: "resolved " + thread.ID}
		}
		if strings.TrimSpace(call.Body) == "" {
			return failed("the reply is empty")
		}
		delete(session.awaiting, thread.ID)
		session.log(domain.ThreadReplied{ThreadID: thread.ID, Body: call.Body, ToolUseID: called.ToolUseID, At: now})
		return domain.ReviewToolAnswer{Text: "replied in thread " + thread.ID}
	case domain.ReviewAnnotate:
		repo, err := session.annotatedRepo(call.Repo)
		if err != nil {
			return failed(err.Error())
		}
		filePath := path.Clean(strings.TrimPrefix(call.Path, repo+"/"))
		if call.Path == "" || path.IsAbs(filePath) || filePath == ".." || strings.HasPrefix(filePath, "../") {
			return failed(fmt.Sprintf("path %q must be relative to the repository", call.Path))
		}
		first, last, err := domain.ParseLines(call.Lines)
		if err != nil {
			return failed(err.Error())
		}
		if strings.TrimSpace(call.Body) == "" {
			return failed("the note is empty")
		}
		session.mutex.Lock()
		threadID := session.threads.NextOpenedID()
		session.mutex.Unlock()
		session.log(domain.ThreadOpened{ThreadID: threadID, Repo: repo, Path: filePath, FirstLine: first, LastLine: last,
			Body: call.Body, ToolUseID: called.ToolUseID, At: now})
		return domain.ReviewToolAnswer{Text: "opened thread " + threadID}
	}
	return failed("unknown review call " + string(call.Kind))
}

// annotatedRepo finds the workspace repo an annotation names; an empty
// name stands for the only one.
func (session *session) annotatedRepo(name string) (string, error) {
	repos := session.workspace.Repos
	name = strings.Trim(name, "/")
	if name == "" || name == "." {
		if len(repos) == 1 {
			return repos[0].Name, nil
		}
	}
	names := make([]string, 0, len(repos))
	for _, repo := range repos {
		if repo.Name == name || path.Base(name) == repo.Name {
			return repo.Name, nil
		}
		names = append(names, repo.Name)
	}
	if len(repos) == 0 {
		return "", errors.New("the workspace has no repository")
	}
	return "", fmt.Errorf("repo %q is not in the workspace; it has %s", name, strings.Join(names, ", "))
}
