package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func testMCPServers() []domain.MCPServer {
	return []domain.MCPServer{
		{Name: "forgejo", Status: domain.MCPConnected, Scope: "project", Transport: "stdio", Version: "2.1.0", Tools: []string{"create_issue", "list_repo_issues"}},
		{Name: "sentry", Status: domain.MCPNeedsAuth, Scope: "user", Transport: "http"},
		{Name: "broken", Status: domain.MCPFailed, Scope: "dynamic", Transport: "stdio", Error: "ENOENT: no such file"},
	}
}

// mcpTestModel opens :mcps with a browser that records what it opens.
func mcpTestModel(t *testing.T, chat *fakeChat) (model, *[]string) {
	t.Helper()
	chatModel := newTestModel(chat)
	opened := &[]string{}
	chatModel.openURL = func(url string) error {
		*opened = append(*opened, url)
		return nil
	}
	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("mcps")})...)
	if !chatModel.mcpView.open {
		t.Fatal(":mcps did not open")
	}
	return chatModel, opened
}

func TestMCPListShowsServersAndTheirTools(t *testing.T) {
	chat := &fakeChat{mcpServers: testMCPServers()}
	chatModel, _ := mcpTestModel(t, chat)

	body := ansiStrip(chatModel.bodyView())
	for _, want := range []string{"MCP servers · 1 of 3 connected", "forgejo", "project · stdio · v2.1.0 · 2 tools", "needs auth", "failed"} {
		if !strings.Contains(body, want) {
			t.Errorf("list lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "create_issue") || strings.Contains(body, "ENOENT") {
		t.Errorf("tools or error shown before enter:\n%s", body)
	}

	chatModel = pressAndRun(t, chatModel, enterKey, letter('j'), letter('j'), enterKey)
	body = ansiStrip(chatModel.bodyView())
	for _, want := range []string{"create_issue, list_repo_issues", "ENOENT: no such file"} {
		if !strings.Contains(body, want) {
			t.Errorf("expanded list lacks %q:\n%s", want, body)
		}
	}

	chat.mcpServers[1].Status = domain.MCPConnected
	chatModel = pressAndRun(t, chatModel, letter('r'))
	if chat.mcpLoads != 2 {
		t.Errorf("loaded the servers %d times", chat.mcpLoads)
	}
	if body := ansiStrip(chatModel.bodyView()); !strings.Contains(body, "2 of 3 connected") {
		t.Errorf("refresh not shown:\n%s", body)
	}

	chatModel = pressAndRun(t, chatModel, escKey)
	if chatModel.mcpView.open {
		t.Error("list still open after esc")
	}
}

func TestMCPListWithoutServers(t *testing.T) {
	chatModel, _ := mcpTestModel(t, &fakeChat{})
	if body := ansiStrip(chatModel.bodyView()); !strings.Contains(body, "the agent has no MCP servers") {
		t.Errorf("body:\n%s", body)
	}
}

func TestMCPReloadAndReconnect(t *testing.T) {
	chat := &fakeChat{mcpServers: testMCPServers()}
	chatModel := newTestModel(chat)
	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("mcps reload")})...)
	if !chatModel.mcpView.open || chat.reloads != 1 {
		t.Fatalf("open %v, reloads %d", chatModel.mcpView.open, chat.reloads)
	}
	if body := ansiStrip(chatModel.bodyView()); !strings.Contains(body, "3 of 3 connected") {
		t.Errorf("reload not shown:\n%s", body)
	}
	if chatModel.notice != "reloaded: 3 connected" {
		t.Errorf("notice %q", chatModel.notice)
	}

	chat.mcpServers[2].Status = domain.MCPFailed
	chatModel = pressAndRun(t, chatModel, letter('G'), letter('c'))
	if !slices.Equal(chat.reconnected, []string{"broken"}) {
		t.Errorf("reconnected %v", chat.reconnected)
	}
	if chatModel.notice != "reconnected broken" {
		t.Errorf("notice %q", chatModel.notice)
	}
}

func TestMCPCommandCompletesReload(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	chatModel = pressAndRun(t, chatModel, letter(':'))
	for _, character := range "mcps r" {
		chatModel, _ = press(t, chatModel, letter(character))
	}
	chatModel, _ = press(t, chatModel, tea.KeyPressMsg{Code: tea.KeyTab})
	if chatModel.command.text != "mcps reload" {
		t.Errorf("completed to %q", chatModel.command.text)
	}
}

func TestMCPSignInTakesAPastedRedirect(t *testing.T) {
	chat := &fakeChat{mcpServers: testMCPServers(), signIn: domain.MCPSignIn{URL: "https://mcp.sentry.dev/oauth/authorize", AwaitsRedirect: true}}
	chatModel, opened := mcpTestModel(t, chat)

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('a'))
	if !slices.Equal(chat.signIns, []string{"sentry"}) || !slices.Equal(*opened, []string{"https://mcp.sentry.dev/oauth/authorize"}) {
		t.Fatalf("signed in to %v, opened %v", chat.signIns, *opened)
	}
	body := ansiStrip(chatModel.bodyView())
	for _, want := range []string{"Sign in to sentry", "https://mcp.sentry.dev/oauth/authorize", "Waiting for the sign-in"} {
		if !strings.Contains(body, want) {
			t.Errorf("sign-in lacks %q:\n%s", want, body)
		}
	}

	for _, character := range "http:" {
		chatModel, _ = press(t, chatModel, letter(character))
	}
	updated, _ := chatModel.Update(tea.PasteMsg{Content: "//localhost:5/callback?code=c\n"})
	chatModel = updated.(model)
	chatModel = pressAndRun(t, chatModel, enterKey)
	if !slices.Equal(chat.redirects, []string{"sentry http://localhost:5/callback?code=c"}) {
		t.Errorf("redirects %v", chat.redirects)
	}
	if chatModel.mcpView.signIn != nil || chatModel.notice != "sentry connected" {
		t.Errorf("sign-in %+v, notice %q", chatModel.mcpView.signIn, chatModel.notice)
	}
}

func TestMCPSignInEndsOnceTheServerConnects(t *testing.T) {
	chat := &fakeChat{mcpServers: testMCPServers(), signIn: domain.MCPSignIn{URL: "https://auth.example", AwaitsRedirect: true}}
	chatModel, _ := mcpTestModel(t, chat)
	chatModel = pressAndRun(t, chatModel, letter('j'), letter('a'))
	if chatModel.mcpView.signIn == nil {
		t.Fatal("no sign-in shown")
	}

	chat.connect("sentry")
	updated, cmd := chatModel.Update(mcpPollMsg{signIn: chatModel.mcpView.signIn.number})
	chatModel = runCmd(t, updated.(model), cmd)
	if chatModel.mcpView.signIn != nil {
		t.Error("sign-in still shown after the server connected")
	}
	if _, cmd := chatModel.Update(mcpPollMsg{signIn: 1}); cmd != nil {
		t.Error("polls after the sign-in ended")
	}
}

func TestMCPSignInOnAConnectorReconnectsOnEnter(t *testing.T) {
	chat := &fakeChat{mcpServers: testMCPServers(), signIn: domain.MCPSignIn{URL: "https://claude.ai/start-auth"}}
	chatModel, _ := mcpTestModel(t, chat)
	chatModel.openURL = func(string) error { return errors.New("no display") }

	chatModel = pressAndRun(t, chatModel, letter('j'), letter('a'))
	body := ansiStrip(chatModel.bodyView())
	for _, want := range []string{"could not open a browser: no display", "https://claude.ai/start-auth", "press enter to reconnect sentry"} {
		if !strings.Contains(body, want) {
			t.Errorf("sign-in lacks %q:\n%s", want, body)
		}
	}
	chatModel = pressAndRun(t, chatModel, enterKey)
	if !slices.Equal(chat.reconnected, []string{"sentry"}) || chatModel.mcpView.signIn != nil {
		t.Errorf("reconnected %v, sign-in %+v", chat.reconnected, chatModel.mcpView.signIn)
	}
}
