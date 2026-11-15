package chat

import (
	"context"
	"reflect"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func TestContextAndRateLimitsArePublished(t *testing.T) {
	fixture := newFixture()
	chat, err := fixture.service.Open(context.Background(), port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	limits := []domain.RateLimit{{Window: 5 * time.Hour, Utilization: 0.3}}
	fixture.agent.events <- domain.TurnBegan{}
	fixture.agent.events <- domain.ContextUsed{Usage: domain.ContextUsage{UsedTokens: 24000}}
	fixture.agent.events <- domain.ContextUsed{ParentToolUseID: "agent1", Usage: domain.ContextUsage{UsedTokens: 6000, WindowTokens: 200000}}
	fixture.agent.events <- domain.RateLimitsReported{Limits: limits}
	fixture.agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	var contexts []domain.ContextChanged
	var rateLimits []domain.RateLimitsChanged
	for _, update := range updatesUntil(t, chat, isTurnRecorded) {
		switch update := update.(type) {
		case domain.ContextChanged:
			contexts = append(contexts, update)
		case domain.RateLimitsChanged:
			rateLimits = append(rateLimits, update)
		}
	}
	wantContexts := []domain.ContextChanged{
		{Usage: domain.ContextUsage{UsedTokens: 24000}},
		{Agent: "agent1", Usage: domain.ContextUsage{UsedTokens: 6000, WindowTokens: 200000}},
	}
	if !reflect.DeepEqual(contexts, wantContexts) {
		t.Errorf("contexts %+v, want %+v", contexts, wantContexts)
	}
	if want := []domain.RateLimitsChanged{{Limits: limits}}; !reflect.DeepEqual(rateLimits, want) {
		t.Errorf("rate limits %+v, want %+v", rateLimits, want)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}
