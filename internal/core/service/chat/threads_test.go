package chat

import (
	"context"
	"reflect"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func commentOnApi(t *testing.T, body string) domain.ReviewComment {
	t.Helper()
	file := domain.FileDiff{Repo: "api", NewPath: "x.go", Hunks: []domain.Hunk{
		{NewStart: 1, NewLines: 1, Lines: []domain.DiffLine{{Kind: domain.LineAdded, NewNo: 1, Text: "x := 1"}}},
	}}
	comment, err := domain.NewReviewComment(file, 1, "api-3", 0, 0, body)
	if err != nil {
		t.Fatal(err)
	}
	return comment
}

// sendComment sends a comment, has the agent take it up and returns it
// with its ID.
func sendComment(t *testing.T, fixture fixture, chat port.ChatSession, body string) domain.ReviewComment {
	t.Helper()
	comment := commentOnApi(t, body)
	if err := chat.SendReview(context.Background(), []domain.ReviewComment{comment}, ""); err != nil {
		t.Fatal(err)
	}
	<-fixture.agent.sent
	takeUp(fixture.agent)
	nextUpdate(t, chat)
	nextUpdate(t, chat)
	comment.ID = "c1"
	return comment
}

func callReviewTool(t *testing.T, fixture fixture, chat port.ChatSession, callID string, call domain.ReviewCall) domain.ReviewToolAnswer {
	t.Helper()
	fixture.agent.events <- domain.ReviewToolCalled{CallID: callID, ToolUseID: "tool-" + callID, Call: call}
	fixture.agent.events <- domain.AgentWarning{Text: "sync"}
	for {
		if warning, ok := nextUpdate(t, chat).(domain.ChatWarning); ok && warning.Text == "sync" {
			break
		}
	}
	fixture.agent.mutex.Lock()
	defer fixture.agent.mutex.Unlock()
	answer, answered := fixture.agent.reviewAnswers[callID]
	if !answered {
		t.Fatalf("call %s not answered", callID)
	}
	return answer
}

func TestReviewToolsWriteThreads(t *testing.T) {
	fixture := newFixture()
	fixture.launcher.capabilities.ReviewTools = true
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !fixture.launcher.launches[0].ReviewTools {
		t.Error("review tools not offered at launch")
	}
	comment := sendComment(t, fixture, chat, "Why 1?")

	if answer := callReviewTool(t, fixture, chat, "r1", domain.ReviewCall{Kind: domain.ReviewReply, ThreadID: "c1", Body: "It counts from one."}); answer.IsError {
		t.Fatalf("reply refused: %s", answer.Text)
	}
	if answer := callReviewTool(t, fixture, chat, "r2", domain.ReviewCall{Kind: domain.ReviewReply, ThreadID: "c9", Body: "?"}); !answer.IsError {
		t.Error("reply to an unknown thread accepted")
	}
	if answer := callReviewTool(t, fixture, chat, "r3", domain.ReviewCall{Kind: domain.ReviewAnnotate, Repo: "web", Path: "web/app.ts", Lines: "3-4", Body: "Look here."}); answer.IsError || answer.Text != "opened thread a1" {
		t.Fatalf("annotation answered %+v", answer)
	}
	if answer := callReviewTool(t, fixture, chat, "r4", domain.ReviewCall{Kind: domain.ReviewAnnotate, Repo: "nope", Path: "x", Lines: "1", Body: "?"}); !answer.IsError {
		t.Error("annotation of an unknown repo accepted")
	}
	if answer := callReviewTool(t, fixture, chat, "r5", domain.ReviewCall{Kind: domain.ReviewAnnotate, Repo: "api", Path: "../x", Lines: "1", Body: "?"}); !answer.IsError {
		t.Error("annotation outside the repo accepted")
	}
	if answer := callReviewTool(t, fixture, chat, "r6", domain.ReviewCall{Kind: domain.ReviewResolve, ThreadID: "a1"}); answer.IsError {
		t.Fatalf("resolve refused: %s", answer.Text)
	}
	fixture.agent.events <- domain.AgentText{Text: "Done."}
	fixture.agent.events <- domain.TurnEnded{}
	updatesUntil(t, chat, isTurnRecorded)

	want := []domain.AgentThread{
		{ID: "c1", Comment: &comment, Repo: "api", Path: "x.go", Messages: []domain.ThreadMessage{
			{Author: domain.AuthorUser, Body: "Why 1?", At: testTime},
			{Author: domain.AuthorAgent, Body: "It counts from one.", At: testTime},
		}},
		{ID: "a1", Repo: "web", Path: "app.ts", FirstLine: 3, LastLine: 4, Resolved: true, Messages: []domain.ThreadMessage{
			{Author: domain.AuthorAgent, Body: "Look here.", At: testTime},
		}},
	}
	if got := chat.Threads(); !reflect.DeepEqual(got, want) {
		t.Errorf("threads\n got %#v\nwant %#v", got, want)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestUnansweredThreadTakesTheTurnsLastReply(t *testing.T) {
	fixture := newFixture()
	fixture.launcher.capabilities.ReviewTools = true
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sendComment(t, fixture, chat, "Why 1?")
	fixture.agent.events <- domain.AgentText{Text: "Thinking about it."}
	fixture.agent.events <- domain.AgentText{Text: "It counts from one."}
	fixture.agent.events <- domain.TurnEnded{}
	updates := updatesUntil(t, chat, isTurnRecorded)
	fallback := domain.ThreadReplied{ThreadID: "c1", Body: "It counts from one.", FromChat: true, At: testTime}
	if added := updates[len(updates)-2]; !reflect.DeepEqual(added, domain.EntryAdded{Entry: fallback}) {
		t.Errorf("before the turn's record: %#v, want the reply taken from the chat", added)
	}

	if err := chat.ReplyToThread(context.Background(), "c1", "And why not 0?"); err != nil {
		t.Fatal(err)
	}
	if err := chat.ReplyToThread(context.Background(), "c7", "?"); err == nil {
		t.Error("reply to an unknown thread accepted")
	}
	expectSent(t, fixture.agent, "<review_reply thread=\"c1\">\nAnd why not 0?\n</review_reply>\n")
	takeUp(fixture.agent)
	nextUpdate(t, chat)
	nextUpdate(t, chat)
	callReviewTool(t, fixture, chat, "r1", domain.ReviewCall{Kind: domain.ReviewReply, ThreadID: "c1", Body: "Zero is taken."})
	fixture.agent.events <- domain.AgentText{Text: "Answered in the thread."}
	fixture.agent.events <- domain.TurnEnded{}
	updatesUntil(t, chat, isTurnRecorded)

	thread := chat.Threads()[0]
	var bodies []string
	for _, message := range thread.Messages {
		bodies = append(bodies, string(message.Author)+": "+message.Body)
	}
	want := []string{"user: Why 1?", "agent: It counts from one.", "user: And why not 0?", "agent: Zero is taken."}
	if !reflect.DeepEqual(bodies, want) {
		t.Errorf("thread %q, want %q", bodies, want)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestRepliesTakeNoCommentID(t *testing.T) {
	history := []domain.ChatEntry{
		domain.UserComments{Comments: []domain.ReviewComment{{ID: "c1", Body: "a"}, {ReplyTo: "c1", Body: "b"}}, At: time.Time{}},
	}
	if count := commentCount(history); count != 1 {
		t.Errorf("counted %d comments, want 1", count)
	}
}
