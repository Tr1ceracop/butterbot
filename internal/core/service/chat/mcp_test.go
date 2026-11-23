package chat

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func TestMCPServersNeedTheCapability(t *testing.T) {
	for _, capable := range []bool{true, false} {
		fixture := newFixture()
		fixture.launcher.capabilities.MCPServers = capable
		fixture.agent.mcpServers = []domain.MCPServer{{Name: "forgejo", Status: domain.MCPConnected}}
		ctx := context.Background()
		chat, err := fixture.service.Open(ctx, port.ChatOptions{})
		if err != nil {
			t.Fatal(err)
		}
		servers, err := chat.MCPServers(ctx)
		if err != nil || (len(servers) == 1) != capable {
			t.Errorf("capable %v: servers %v, %v", capable, servers, err)
		}
		if err := closeChat(t, chat); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReloadMCPServersReconnectsAllButDisabled(t *testing.T) {
	fixture := newFixture()
	fixture.launcher.capabilities.MCPServers = true
	fixture.agent.mcpServers = []domain.MCPServer{
		{Name: "forgejo", Status: domain.MCPFailed},
		{Name: "sentry", Status: domain.MCPNeedsAuth},
		{Name: "off", Status: domain.MCPDisabled},
	}
	fixture.agent.reconnectErrs = map[string]error{"sentry": errors.New("needs auth")}
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}

	servers, err := chat.ReloadMCPServers(ctx)
	if err == nil || !strings.Contains(err.Error(), "sentry: needs auth") {
		t.Errorf("error %v", err)
	}
	if !slices.Equal(fixture.agent.reconnected, []string{"forgejo"}) {
		t.Errorf("reconnected %v", fixture.agent.reconnected)
	}
	if len(servers) != 3 || servers[0].Status != domain.MCPConnected {
		t.Errorf("servers after reload %+v", servers)
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}

func TestMCPChangesNeedTheCapability(t *testing.T) {
	fixture := newFixture()
	ctx := context.Background()
	chat, err := fixture.service.Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.ReconnectMCPServer(ctx, "forgejo"); err == nil {
		t.Error("reconnected without the capability")
	}
	if _, err := chat.ReloadMCPServers(ctx); err == nil {
		t.Error("reloaded without the capability")
	}
	if _, err := chat.SignInMCPServer(ctx, "sentry"); err == nil {
		t.Error("signed in without the capability")
	}
	if err := closeChat(t, chat); err != nil {
		t.Fatal(err)
	}
}
