package chat

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func TestSetModelFindsTheNamedModelAndReportsTheChange(t *testing.T) {
	fixture := newFixture()
	fixture.launcher.capabilities.ModelChoice = true
	opus := domain.AgentModel{ID: "opus", Resolved: "claude-opus-5-5", Name: "Opus 5.5"}
	fixture.agent.models = []domain.AgentModel{{ID: "sonnet", Name: "Sonnet 5.5"}, opus}
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}

	models, err := chat.Models(ctx)
	if err != nil || len(models) != 2 {
		t.Fatalf("models %v, %v", models, err)
	}
	chosen, err := chat.SetModel(ctx, "opus 5.5")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.AgentModel{ID: "opus", Resolved: "resolved-opus", Name: "Opus 5.5"}
	if chosen != want {
		t.Errorf("chose %+v", chosen)
	}
	expectUpdates(t, chat, domain.ModelChanged{Model: want})

	if _, err := chat.SetModel(ctx, "claude-unlisted-1"); err != nil {
		t.Fatal(err)
	}
	expectUpdates(t, chat, domain.ModelChanged{Model: domain.AgentModel{ID: "claude-unlisted-1", Resolved: "resolved-claude-unlisted-1", Name: "claude-unlisted-1"}})
	if got := fixture.agent.modelsSet; !slices.Equal(got, []string{"opus", "claude-unlisted-1"}) {
		t.Errorf("agent got models %v", got)
	}

	fixture.agent.setModelErr = errors.New("Model 'nope' not found")
	if _, err := chat.SetModel(ctx, "nope"); err == nil || err.Error() != "Model 'nope' not found" {
		t.Errorf("unknown model: %v", err)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestSetModelNeedsModelChoice(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if models, err := chat.Models(ctx); err != nil || len(models) != 0 {
		t.Errorf("models %v, %v", models, err)
	}
	if _, err := chat.SetModel(ctx, "opus"); err == nil {
		t.Error("switched the model of an agent that cannot")
	}
	if len(fixture.agent.modelsSet) != 0 {
		t.Errorf("agent got models %v", fixture.agent.modelsSet)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}
