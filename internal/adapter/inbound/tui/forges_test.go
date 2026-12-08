package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// fakeForgeSettings keeps the entries in memory and answers each check
// with what checks holds for the host.
type fakeForgeSettings struct {
	entries    []domain.ForgeEntry
	loadErr    error
	suggestion *domain.ForgeEntry
	checks     map[string]domain.ForgeAccess
	puts       []string
	checked    []string
}

func (settings *fakeForgeSettings) List(context.Context) (domain.ForgeList, error) {
	list := domain.ForgeList{Location: "/home/me/.config/butterbot/forges.json"}
	if settings.loadErr != nil {
		return list, settings.loadErr
	}
	for _, entry := range settings.entries {
		listing := domain.ForgeListing{Entry: entry}
		if entry.TokenSource == domain.TokenFromEnv && entry.Type == domain.ForgeGitLab {
			listing.TokenVariable = "GITLAB_TOKEN"
		}
		list.Forges = append(list.Forges, listing)
	}
	return list, nil
}

func (settings *fakeForgeSettings) Put(_ context.Context, replacing string, entry domain.ForgeEntry) error {
	settings.puts = append(settings.puts, replacing)
	position := slices.IndexFunc(settings.entries, func(existing domain.ForgeEntry) bool { return existing.Host == replacing })
	entries := slices.Clone(settings.entries)
	if replacing == "" {
		entries = append(entries, entry)
	} else {
		entries[position] = entry
	}
	if err := domain.ValidateForges(entries); err != nil {
		return err
	}
	settings.entries = entries
	return nil
}

func (settings *fakeForgeSettings) Delete(_ context.Context, host string) error {
	settings.entries = slices.DeleteFunc(settings.entries, func(entry domain.ForgeEntry) bool { return entry.Host == host })
	return nil
}

func (settings *fakeForgeSettings) Suggest(context.Context) (domain.ForgeEntry, bool) {
	if settings.suggestion == nil {
		return domain.ForgeEntry{}, false
	}
	return *settings.suggestion, true
}

func (settings *fakeForgeSettings) Check(_ context.Context, host string) (domain.ForgeAccess, error) {
	settings.checked = append(settings.checked, host)
	return settings.checks[host], nil
}

func forgesModel(t *testing.T, settings *fakeForgeSettings) model {
	t.Helper()
	chatModel := newTestModel(&fakeChat{})
	chatModel.forgeSettings = settings
	chatModel = resized(chatModel, 140, 30)
	chatModel = pressAndRun(t, chatModel, expandCommands([]tea.KeyPressMsg{command("forges")})...)
	if !chatModel.forgesView.open {
		t.Fatal(":forges did not open")
	}
	return chatModel
}

func typeInto(t *testing.T, chatModel model, text string) model {
	t.Helper()
	for _, character := range text {
		chatModel, _ = press(t, chatModel, letter(character))
	}
	return chatModel
}

func TestForgesListShowsEntriesAndTokenSources(t *testing.T) {
	settings := &fakeForgeSettings{entries: []domain.ForgeEntry{
		{Host: "git.example", Type: domain.ForgeForgejo, TokenSource: domain.TokenFromEnv},
		{Host: "gitlab.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv},
		{Host: "work", Type: domain.ForgeGitLab, URL: "https://gitlab.work", TokenSource: domain.TokenFromCommand, TokenValue: "glab config get token"},
		{Host: "codeberg.org", Type: domain.ForgeForgejo, TokenSource: domain.TokenPlain, TokenValue: "secret"},
	}}
	chatModel := forgesModel(t, settings)
	view := plainView(chatModel)
	assertContains(t, view, "Forges · /home/me/.config/butterbot/forges.json",
		"git.example     forgejo  none", "gitlab.example  gitlab   env GITLAB_TOKEN", "work            gitlab   command", "codeberg.org    forgejo  token",
		"a add", "t test")
	if strings.Contains(view, "secret") || strings.Contains(view, "glab config") {
		t.Errorf("the list shows a token or command:\n%s", view)
	}
	chatModel = pressAndRun(t, chatModel, letter('j'), letter('j'))
	assertContains(t, plainView(chatModel), "https://gitlab.work")
	chatModel = pressAndRun(t, chatModel, escKey)
	if chatModel.forgesView.open {
		t.Error("esc left :forges open")
	}
}

func TestForgesAddPrefillsTheWorkspaceRemote(t *testing.T) {
	settings := &fakeForgeSettings{suggestion: &domain.ForgeEntry{Host: "gitlab.work.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv}}
	chatModel := forgesModel(t, settings)
	assertContains(t, plainView(chatModel), "no forges: a adds one")
	chatModel = pressAndRun(t, chatModel, letter('a'))
	form := chatModel.forgesView.form
	if form == nil || form.host != "gitlab.work.example" || form.forgeType != domain.ForgeGitLab || form.replacing != "" {
		t.Fatalf("form %+v", form)
	}
	assertContains(t, plainView(chatModel), "Add forge", "gitlab.work.example", "‹ gitlab ›", "‹ environment ›", "$GITLAB_TOKEN")

	// url, then token source: command, then the command itself.
	chatModel = pressAndRun(t, chatModel, tabKey, tabKey)
	chatModel = typeInto(t, chatModel, "https://gitlab.work.example")
	chatModel = pressAndRun(t, chatModel, tabKey, letter(' '), tabKey)
	chatModel = typeInto(t, chatModel, "glab config get token --host gitlab.work.example")
	assertContains(t, plainView(chatModel), "command       glab config get token --host gitlab.work.example")
	chatModel = pressAndRun(t, chatModel, enterKey)
	want := domain.ForgeEntry{Host: "gitlab.work.example", Type: domain.ForgeGitLab, URL: "https://gitlab.work.example", TokenSource: domain.TokenFromCommand, TokenValue: "glab config get token --host gitlab.work.example"}
	if len(settings.entries) != 1 || settings.entries[0] != want {
		t.Fatalf("saved %+v", settings.entries)
	}
	if chatModel.forgesView.form != nil || chatModel.notice != "saved gitlab.work.example" {
		t.Errorf("after saving: form %+v, notice %q", chatModel.forgesView.form, chatModel.notice)
	}
	assertContains(t, plainView(chatModel), "gitlab.work.example  gitlab  command")
}

func TestForgesAddWithoutSuggestionAndInvalidEntry(t *testing.T) {
	settings := &fakeForgeSettings{}
	chatModel := forgesModel(t, settings)
	chatModel = pressAndRun(t, chatModel, letter('a'))
	if form := chatModel.forgesView.form; form == nil || form.host != "" || form.field != formHost {
		t.Fatalf("form %+v", form)
	}
	chatModel = typeInto(t, chatModel, "codeberg.org")
	chatModel = pressAndRun(t, chatModel, enterKey)
	if chatModel.forgesView.form == nil || !strings.Contains(chatModel.forgesView.form.err, "neither") || len(settings.entries) != 0 {
		t.Fatalf("saved without a type: %+v", settings.entries)
	}
	assertContains(t, plainView(chatModel), "type \"\" is neither")

	// type: forgejo, then a plain token, pasted and masked.
	chatModel = pressAndRun(t, chatModel, tabKey, letter(' '), letter(' '), tabKey, tabKey, letter(' '), letter(' '), tabKey)
	updated, _ := chatModel.Update(tea.PasteMsg{Content: "s3cr3t\n"})
	chatModel = updated.(model)
	view := plainView(chatModel)
	assertContains(t, view, "token         ••••••", "mode 0600")
	if strings.Contains(view, "s3cr3t") {
		t.Errorf("the token shows:\n%s", view)
	}
	chatModel = pressAndRun(t, chatModel, enterKey)
	want := domain.ForgeEntry{Host: "codeberg.org", Type: domain.ForgeForgejo, TokenSource: domain.TokenPlain, TokenValue: "s3cr3t"}
	if len(settings.entries) != 1 || settings.entries[0] != want {
		t.Errorf("saved %+v", settings.entries)
	}
}

func TestForgesEditAndDelete(t *testing.T) {
	settings := &fakeForgeSettings{entries: []domain.ForgeEntry{
		{Host: "git.example", Type: domain.ForgeForgejo, TokenSource: domain.TokenFromEnv},
		{Host: "gitlab.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenPlain, TokenValue: "old"},
	}}
	chatModel := forgesModel(t, settings)
	chatModel = pressAndRun(t, chatModel, letter('j'), letter('e'))
	form := chatModel.forgesView.form
	if form == nil || form.replacing != "gitlab.example" || form.tokenValues[domain.TokenPlain] != "old" {
		t.Fatalf("form %+v", form)
	}
	assertContains(t, plainView(chatModel), "Edit gitlab.example")
	// The token field: clear it and type a new one.
	chatModel = pressAndRun(t, chatModel, shiftTabKey, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	chatModel = typeInto(t, chatModel, "new")
	chatModel = pressAndRun(t, chatModel, enterKey)
	if settings.puts[0] != "gitlab.example" || settings.entries[1].TokenValue != "new" || settings.entries[0].Host != "git.example" {
		t.Fatalf("entries %+v", settings.entries)
	}

	chatModel = pressAndRun(t, chatModel, letter('k'), letter('x'))
	assertContains(t, plainView(chatModel), "delete git.example? y/n", "y delete")
	chatModel = pressAndRun(t, chatModel, letter('n'))
	if len(settings.entries) != 2 {
		t.Fatal("n deleted")
	}
	chatModel = pressAndRun(t, chatModel, letter('x'), letter('y'))
	if len(settings.entries) != 1 || settings.entries[0].Host != "gitlab.example" || chatModel.notice != "deleted git.example" {
		t.Errorf("after y: %+v, notice %q", settings.entries, chatModel.notice)
	}
}

func TestForgesTestShowsEachResult(t *testing.T) {
	now := time.Now()
	settings := &fakeForgeSettings{
		entries: []domain.ForgeEntry{
			{Host: "gitlab.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv},
			{Host: "ro.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv},
			{Host: "soon.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv},
			{Host: "git.example", Type: domain.ForgeForgejo, TokenSource: domain.TokenFromEnv},
			{Host: "none.example", Type: domain.ForgeGitLab, TokenSource: domain.TokenFromEnv},
		},
		checks: map[string]domain.ForgeAccess{
			"gitlab.example": {Outcome: domain.AccessCanPost, Project: "mobile/x/y", Role: "Maintainer", Scopes: []string{"api"}, ExpiresAt: time.Date(now.Year()+1, 12, 31, 0, 0, 0, 0, time.UTC)},
			"ro.example":     {Outcome: domain.AccessReadOnly, Scopes: []string{"read_api"}, Detail: "token lacks api scope"},
			"soon.example":   {Outcome: domain.AccessTokenValid, ExpiresAt: now.AddDate(0, 0, 5)},
			"git.example":    {Outcome: domain.AccessTokenRejected},
			"none.example":   {Outcome: domain.AccessNoToken, Detail: "set GITLAB_TOKEN or a token source"},
		},
	}
	chatModel := forgesModel(t, settings)
	_, cmd := press(t, chatModel, letter('t'))
	pressed, _ := press(t, chatModel, letter('t'))
	if !pressed.forgesView.checking() || !pressed.animating() {
		t.Error("no spinner while testing")
	}
	assertContains(t, plainView(pressed), "testing…")
	chatModel = runCmd(t, pressed, cmd)
	if len(settings.checked) != 5 || chatModel.forgesView.checking() {
		t.Fatalf("checked %v", settings.checked)
	}
	assertContains(t, plainView(chatModel),
		"✓ can post reviews on mobile/x/y (Maintainer, api, expires "+time.Date(now.Year()+1, 12, 31, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)+")",
		"⚠ read only: token lacks api scope (read_api)",
		"⚠ token valid (expires "+now.AddDate(0, 0, 5).Format(time.DateOnly)+" (in 4 days))",
		"✗ token rejected",
		"✗ no token (set GITLAB_TOKEN or a token source)",
	)
}

func TestForgesInvalidFileIsReadOnly(t *testing.T) {
	settings := &fakeForgeSettings{loadErr: errors.New("forges.json: invalid character '}'")}
	chatModel := forgesModel(t, settings)
	assertContains(t, plainView(chatModel), "forges.json: invalid character '}'", "read-only until the file is fixed")
	chatModel = pressAndRun(t, chatModel, letter('a'), letter('e'), letter('x'))
	if chatModel.forgesView.form != nil || chatModel.forgesView.deleting != "" || len(settings.puts) != 0 {
		t.Errorf("edits offered on an invalid file: %+v", chatModel.forgesView)
	}
	if hints := lineWith(t, plainView(chatModel), "esc back"); strings.Contains(hints, "a add") {
		t.Errorf("hints %q", hints)
	}
}

func TestForgesFromTheReviewGoBackToIt(t *testing.T) {
	reviewer := &fakeReviewer{}
	chatModel := reviewModel(t, &fakeChat{}, reviewer, Options{Forges: &fakeForgeSettings{}})
	chatModel = pressAndRun(t, chatModel, command("review"), command("forges"))
	if !chatModel.forgesView.open || chatModel.reviewPage.open {
		t.Fatalf("forges open %v, review open %v", chatModel.forgesView.open, chatModel.reviewPage.open)
	}
	chatModel = pressAndRun(t, chatModel, escKey)
	if chatModel.forgesView.open || !chatModel.reviewPage.open || !slices.Equal(reviewer.opened, []string{"api", "api"}) {
		t.Errorf("after esc: forges open %v, review open %v, opened %v", chatModel.forgesView.open, chatModel.reviewPage.open, reviewer.opened)
	}
}

func TestForgesNeedSettings(t *testing.T) {
	chatModel := pressAndRun(t, newTestModel(&fakeChat{}), command("forges"))
	if chatModel.forgesView.open || chatModel.notice != "forges are not available here" {
		t.Errorf("open %v, notice %q", chatModel.forgesView.open, chatModel.notice)
	}
}

func TestOptionsOpenForges(t *testing.T) {
	settings := &fakeForgeSettings{entries: []domain.ForgeEntry{{Host: "git.example", Type: domain.ForgeForgejo, TokenSource: domain.TokenFromEnv}}}
	chatModel := newModel(context.Background(), &fakeChat{}, Options{Forges: settings, OpenForges: true})
	chatModel = runCmd(t, chatModel, chatModel.Init())
	updated, _ := chatModel.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	chatModel = updated.(model)
	if !chatModel.forgesView.open {
		t.Fatal("not open")
	}
	assertContains(t, plainView(chatModel), "git.example")
}
