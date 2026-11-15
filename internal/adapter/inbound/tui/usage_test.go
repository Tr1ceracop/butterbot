package tui

import (
	"strings"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestContextLabel(t *testing.T) {
	for _, testCase := range []struct {
		usage domain.ContextUsage
		want  string
	}{
		{domain.ContextUsage{UsedTokens: 24186, WindowTokens: 200000}, "12% 24k/200k"},
		{domain.ContextUsage{UsedTokens: 32186, WindowTokens: 1000000}, "3% 32k/1M"},
		{domain.ContextUsage{UsedTokens: 400, WindowTokens: 1500000}, "0% 0k/1.5M"},
		{domain.ContextUsage{UsedTokens: 24186}, "24k"},
	} {
		if got := contextLabel(testCase.usage); got != testCase.want {
			t.Errorf("%+v: %q, want %q", testCase.usage, got, testCase.want)
		}
	}
}

func TestContextColourFollowsThePercent(t *testing.T) {
	styles := map[string]string{"green": doneStyle.Render("x"), "yellow": warningStyle.Render("x"), "red": errorStyle.Render("x")}
	if styles["green"] == styles["yellow"] || styles["yellow"] == styles["red"] {
		t.Fatalf("styles render alike: %q", styles)
	}
	for _, testCase := range []struct {
		percent int
		want    string
	}{
		{0, "green"}, {19, "green"}, {20, "yellow"}, {50, "yellow"}, {51, "red"},
	} {
		if got := contextStyle(testCase.percent).Render("x"); got != styles[testCase.want] {
			t.Errorf("%d%%: not %s", testCase.percent, testCase.want)
		}
	}
}

func TestHeaderShowsTheShownAgentsContext(t *testing.T) {
	chatModel := apply(resized(newTestModel(&fakeChat{}), 120, 30),
		domain.TurnStarted{Index: 1},
		agentCall("a1", "Explore", "find callers", false),
	)
	if strings.Contains(header(chatModel), "%") {
		t.Errorf("context before any report: %q", header(chatModel))
	}
	chatModel = apply(chatModel, domain.ContextChanged{Usage: domain.ContextUsage{UsedTokens: 24000}})
	if !strings.Contains(header(chatModel), "turn 1 · 24k · ") {
		t.Errorf("unknown window: %q", header(chatModel))
	}
	chatModel = apply(chatModel,
		domain.ContextChanged{Usage: domain.ContextUsage{UsedTokens: 24000, WindowTokens: 200000}},
		domain.ContextChanged{Agent: "a1", Usage: domain.ContextUsage{UsedTokens: 120000, WindowTokens: 200000}},
	)
	if !strings.Contains(header(chatModel), "turn 1 · 12% 24k/200k · ") {
		t.Errorf("main agent: %q", header(chatModel))
	}
	chatModel, _ = press(t, chatModel, command("agent find-callers"))
	if !strings.Contains(header(chatModel), "60% 120k/200k") {
		t.Errorf("subagent: %q", header(chatModel))
	}
	chatModel, _ = press(t, chatModel, command("agents"))
	assertContains(t, plainView(chatModel), "12% 24k/200k", "60% 120k/200k")
}

func TestUsageCommandShowsContextsTotalsAndRateLimits(t *testing.T) {
	chat := &fakeChat{turns: []domain.Turn{
		{Index: 1, CostUSD: 0.25, Duration: 90 * time.Second},
		{Index: 2, CostUSD: 0.17, Duration: 102 * time.Second},
	}}
	chatModel := apply(resized(newTestModel(chat), 120, 30),
		domain.EntryAdded{Entry: domain.AgentReply{Text: "main says hi"}},
		agentCall("a1", "Explore", "find callers", false),
		domain.ContextChanged{Agent: "a1", Usage: domain.ContextUsage{UsedTokens: 6000, WindowTokens: 200000}},
	)
	chatModel, _ = press(t, chatModel, command("usage"))
	view := plainView(chatModel)
	assertContains(t, view, "Usage", "main          not reported yet", "find-callers  3% 6k/200k",
		"turns     2", "cost      $0.42", "duration  3m12s", "Rate limits", "esc back")
	if strings.Contains(view, "main says hi") {
		t.Errorf("chat shown with :usage:\n%s", view)
	}

	resetsAt := time.Now().Add(2*time.Hour + 13*time.Minute + 20*time.Second)
	chatModel = apply(chatModel,
		domain.ContextChanged{Usage: domain.ContextUsage{UsedTokens: 24000, WindowTokens: 200000}},
		domain.RateLimitsChanged{Limits: []domain.RateLimit{
			{Window: 5 * time.Hour, Utilization: 0.22, ResetsAt: resetsAt},
			{Window: 7 * 24 * time.Hour, Utilization: 0.6},
		}},
	)
	assertContains(t, plainView(chatModel), "main          12% 24k/200k", "5-hour     22% · resets in 2h 13m", "7-day      60%")

	chatModel, _ = press(t, chatModel, escKey)
	if chatModel.usageOpen || !strings.Contains(plainView(chatModel), "main says hi") {
		t.Errorf("esc leaves :usage open")
	}
}
