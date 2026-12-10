package domain

import (
	"errors"
	"testing"
)

func TestParseLines(t *testing.T) {
	for _, testCase := range []struct {
		lines       string
		first, last int
	}{{"12", 12, 12}, {"12-15", 12, 15}, {" 3 - 4 ", 3, 4}} {
		first, last, err := ParseLines(testCase.lines)
		if err != nil || first != testCase.first || last != testCase.last {
			t.Errorf("%q: %d-%d %v", testCase.lines, first, last, err)
		}
	}
	for _, invalid := range []string{"", "x", "0", "5-3", "1-"} {
		if _, _, err := ParseLines(invalid); !errors.Is(err, ErrInvalidLines) {
			t.Errorf("%q: %v", invalid, err)
		}
	}
}

func TestUserReplyOpensAResolvedThreadAgain(t *testing.T) {
	threads := NewAgentThreads([]ChatEntry{
		ThreadOpened{ThreadID: "a1", Repo: "api", Path: "x.go", FirstLine: 1, LastLine: 1, Body: "note"},
		ThreadResolved{ThreadID: "a1"},
		UserComments{Comments: []ReviewComment{{ReplyTo: "a1", Body: "why?"}}},
	})
	thread, known := threads.Find("a1")
	if !known || thread.Resolved || len(thread.Messages) != 2 || thread.Answered() || !thread.ByAgent() {
		t.Errorf("thread %+v", thread)
	}
	if next := threads.NextOpenedID(); next != "a2" {
		t.Errorf("next id %s", next)
	}
}

func TestReplyIsRenderedAsReviewReply(t *testing.T) {
	got := RenderForAgent([]ReviewComment{{ReplyTo: "c2", Body: " ok? "}}, "")
	if want := "<review_reply thread=\"c2\">\nok?\n</review_reply>\n"; got != want {
		t.Errorf("rendered %q, want %q", got, want)
	}
}
