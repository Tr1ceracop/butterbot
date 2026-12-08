package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// forgesView is the :forges list, shown instead of the chat.
type forgesView struct {
	open     bool
	selected int
	list     domain.ForgeList
	loaded   bool
	// loadErr is why the configuration cannot be read: the list is then
	// read-only, so nothing overwrites the file.
	loadErr string
	// checks are the token tests by lower-case host.
	checks map[string]forgeCheck
	form   *forgeForm
	// deleting is the host whose deletion waits for y.
	deleting string
	// reviewRepo is the review page :forges was opened from; esc goes back to it.
	reviewRepo string
}

type forgeCheck struct {
	running bool
	access  domain.ForgeAccess
	err     string
}

const (
	formHost = iota
	formType
	formURL
	formTokenSource
	formTokenValue
)

type forgeForm struct {
	// replacing is the host of the entry edited, "" for a new one.
	replacing   string
	field       int
	host        string
	forgeType   domain.ForgeType
	url         string
	tokenSource domain.TokenSourceKind
	// tokenValues keep what was typed per source, so cycling through them
	// loses nothing.
	tokenValues map[domain.TokenSourceKind]string
	saving      bool
	err         string
}

type forgesLoadedMsg struct {
	list domain.ForgeList
	err  error
}

type forgeSuggestedMsg struct {
	entry domain.ForgeEntry
	found bool
}

type forgeSavedMsg struct {
	host    string
	deleted bool
	err     error
}

type forgeCheckedMsg struct {
	host   string
	access domain.ForgeAccess
	err    error
}

var tokenSources = []domain.TokenSourceKind{domain.TokenFromEnv, domain.TokenFromCommand, domain.TokenPlain}

func (chatModel *model) openForges() tea.Cmd {
	if chatModel.forgeSettings == nil {
		chatModel.notice = "forges are not available here"
		return nil
	}
	reviewRepo := ""
	if chatModel.reviewPage.open && !chatModel.reviewPage.choosing {
		reviewRepo = chatModel.reviewPage.repo
	}
	chatModel.closeViews()
	view := &chatModel.forgesView
	view.open, view.form, view.deleting, view.reviewRepo = true, nil, "", reviewRepo
	chatModel.pane.focused = false
	return chatModel.loadForges()
}

func (chatModel *model) closeForges() tea.Cmd {
	view := &chatModel.forgesView
	view.open, view.form, view.deleting = false, nil, ""
	if repo := view.reviewRepo; repo != "" {
		view.reviewRepo = ""
		return chatModel.startReview(repo)
	}
	return nil
}

func (chatModel *model) loadForges() tea.Cmd {
	settings, ctx := chatModel.forgeSettings, chatModel.ctx
	return func() tea.Msg {
		list, err := settings.List(ctx)
		return forgesLoadedMsg{list: list, err: err}
	}
}

func (chatModel *model) forgesLoaded(msg forgesLoadedMsg) {
	view := &chatModel.forgesView
	view.list, view.loaded, view.loadErr = msg.list, true, ""
	if msg.err != nil {
		view.loadErr = msg.err.Error()
		view.list.Forges = nil
	}
	view.selected = min(view.selected, max(len(view.list.Forges)-1, 0))
}

func (view forgesView) selectedListing() (domain.ForgeListing, bool) {
	if view.selected < len(view.list.Forges) {
		return view.list.Forges[view.selected], true
	}
	return domain.ForgeListing{}, false
}

func (view forgesView) checking() bool {
	for _, check := range view.checks {
		if check.running {
			return true
		}
	}
	return false
}

func (chatModel *model) handleForgesKey(msg tea.KeyPressMsg) tea.Cmd {
	view := &chatModel.forgesView
	if view.form != nil {
		return chatModel.handleForgeFormKey(msg)
	}
	keystroke := msg.String()
	if view.deleting != "" {
		host := view.deleting
		view.deleting = ""
		if keystroke == "y" {
			settings, ctx := chatModel.forgeSettings, chatModel.ctx
			return func() tea.Msg {
				return forgeSavedMsg{host: host, deleted: true, err: settings.Delete(ctx, host)}
			}
		}
		return nil
	}
	last := len(view.list.Forges) - 1
	selected, hasSelected := view.selectedListing()
	editable := view.loaded && view.loadErr == ""
	switch keystroke {
	case "j", "down":
		view.selected = min(view.selected+1, max(last, 0))
	case "k", "up":
		view.selected = max(view.selected-1, 0)
	case "g", "home":
		view.selected = 0
	case "G", "end":
		view.selected = max(last, 0)
	case "r":
		return chatModel.loadForges()
	case "a":
		if !editable {
			chatModel.notice = "fix the file first: :forges does not overwrite it"
			return nil
		}
		settings, ctx := chatModel.forgeSettings, chatModel.ctx
		return func() tea.Msg {
			entry, found := settings.Suggest(ctx)
			return forgeSuggestedMsg{entry: entry, found: found}
		}
	case "e", "enter":
		if editable && hasSelected {
			view.form = newForgeForm(selected.Entry, selected.Entry.Host)
		}
	case "x":
		if editable && hasSelected {
			view.deleting = selected.Entry.Host
		}
	case "t":
		return chatModel.checkForges()
	case "esc", "q":
		return chatModel.closeForges()
	}
	return nil
}

func newForgeForm(entry domain.ForgeEntry, replacing string) *forgeForm {
	form := &forgeForm{
		replacing:   replacing,
		host:        entry.Host,
		forgeType:   entry.Type,
		url:         entry.URL,
		tokenSource: entry.TokenSource,
		tokenValues: map[domain.TokenSourceKind]string{entry.TokenSource: entry.TokenValue},
	}
	if form.tokenSource == "" {
		form.tokenSource = domain.TokenFromEnv
	}
	if form.forgeType == "" && replacing == "" {
		form.field = formType
		if entry.Host == "" {
			form.field = formHost
		}
	}
	return form
}

func (chatModel *model) forgeSuggested(msg forgeSuggestedMsg) {
	view := &chatModel.forgesView
	if !view.open {
		return
	}
	entry := msg.entry
	if !msg.found {
		entry = domain.ForgeEntry{}
	}
	view.form = newForgeForm(entry, "")
}

func (form *forgeForm) fields() []int {
	if form.tokenSource == domain.TokenFromEnv {
		return []int{formHost, formType, formURL, formTokenSource}
	}
	return []int{formHost, formType, formURL, formTokenSource, formTokenValue}
}

func (form *forgeForm) moveField(step int) {
	fields := form.fields()
	position := 0
	for index, field := range fields {
		if field == form.field {
			position = index
		}
	}
	form.field = fields[(position+step+len(fields))%len(fields)]
}

// text is the text field in focus, nil on a choice.
func (form *forgeForm) text() *string {
	switch form.field {
	case formHost:
		return &form.host
	case formURL:
		return &form.url
	}
	return nil
}

func (form *forgeForm) cycle(step int) {
	switch form.field {
	case formType:
		if form.forgeType == domain.ForgeGitLab {
			form.forgeType = domain.ForgeForgejo
		} else {
			form.forgeType = domain.ForgeGitLab
		}
	case formTokenSource:
		position := 0
		for index, source := range tokenSources {
			if source == form.tokenSource {
				position = index
			}
		}
		form.tokenSource = tokenSources[(position+step+len(tokenSources))%len(tokenSources)]
	}
}

func (form *forgeForm) entry() domain.ForgeEntry {
	entry := domain.ForgeEntry{Host: form.host, Type: form.forgeType, URL: form.url, TokenSource: form.tokenSource}
	if form.tokenSource != domain.TokenFromEnv {
		entry.TokenValue = form.tokenValues[form.tokenSource]
	}
	return entry
}

func (form *forgeForm) edit(change func(string) string) {
	if text := form.text(); text != nil {
		*text = change(*text)
		return
	}
	if form.field == formTokenValue {
		form.tokenValues[form.tokenSource] = change(form.tokenValues[form.tokenSource])
	}
}

func (chatModel *model) handleForgeFormKey(msg tea.KeyPressMsg) tea.Cmd {
	view := &chatModel.forgesView
	form := view.form
	if form.saving {
		return nil
	}
	switch msg.String() {
	case "esc":
		view.form = nil
	case "enter":
		form.saving, form.err = true, ""
		settings, ctx, replacing, entry := chatModel.forgeSettings, chatModel.ctx, form.replacing, form.entry()
		return func() tea.Msg {
			return forgeSavedMsg{host: entry.Host, err: settings.Put(ctx, replacing, entry)}
		}
	case "tab", "down":
		form.moveField(1)
	case "shift+tab", "up":
		form.moveField(-1)
	case "space", " ", "left", "right":
		if form.field == formType || form.field == formTokenSource {
			step := 1
			if msg.String() == "left" {
				step = -1
			}
			form.cycle(step)
			return nil
		}
		if msg.Text != "" {
			form.edit(func(text string) string { return text + msg.Text })
		}
	case "backspace":
		form.edit(func(text string) string {
			runes := []rune(text)
			return string(runes[:max(len(runes)-1, 0)])
		})
	case "ctrl+u":
		form.edit(func(string) string { return "" })
	default:
		if msg.Text != "" {
			form.edit(func(text string) string { return text + msg.Text })
		}
	}
	return nil
}

func (chatModel *model) pasteIntoForgeForm(content string) {
	if form := chatModel.forgesView.form; form != nil && !form.saving {
		pasted := strings.TrimSpace(content)
		form.edit(func(text string) string { return text + pasted })
	}
}

func (chatModel *model) forgeSaved(msg forgeSavedMsg) tea.Cmd {
	view := &chatModel.forgesView
	if form := view.form; form != nil && !msg.deleted {
		form.saving = false
		if msg.err != nil {
			form.err = msg.err.Error()
			return nil
		}
		delete(view.checks, strings.ToLower(form.replacing))
		view.form = nil
	}
	if msg.err != nil {
		chatModel.notice = msg.err.Error()
		return nil
	}
	delete(view.checks, strings.ToLower(msg.host))
	if msg.deleted {
		chatModel.notice = "deleted " + msg.host
	} else {
		chatModel.notice = "saved " + msg.host
	}
	return chatModel.loadForges()
}

// checkForges tests every entry's token at once.
func (chatModel *model) checkForges() tea.Cmd {
	view := &chatModel.forgesView
	if len(view.list.Forges) == 0 {
		return nil
	}
	if view.checks == nil {
		view.checks = map[string]forgeCheck{}
	}
	var cmds []tea.Cmd
	settings, ctx := chatModel.forgeSettings, chatModel.ctx
	for _, listing := range view.list.Forges {
		host := listing.Entry.Host
		if view.checks[strings.ToLower(host)].running {
			continue
		}
		view.checks[strings.ToLower(host)] = forgeCheck{running: true}
		cmds = append(cmds, func() tea.Msg {
			access, err := settings.Check(ctx, host)
			return forgeCheckedMsg{host: host, access: access, err: err}
		})
	}
	return tea.Batch(append(cmds, chatModel.startSpinner())...)
}

func (chatModel *model) forgeChecked(msg forgeCheckedMsg) {
	check := forgeCheck{access: msg.access}
	if msg.err != nil {
		check.err = msg.err.Error()
	}
	if chatModel.forgesView.checks == nil {
		chatModel.forgesView.checks = map[string]forgeCheck{}
	}
	chatModel.forgesView.checks[strings.ToLower(msg.host)] = check
}

func (chatModel model) forgesKeys() []string {
	view := chatModel.forgesView
	switch {
	case view.form != nil:
		return []string{"tab next field", "space toggle", "enter save", "esc cancel"}
	case view.deleting != "":
		return []string{"y delete", "n keep"}
	case view.loadErr != "":
		return []string{"r reload", "esc back"}
	}
	return []string{"j/k select", "a add", "e edit", "x delete", "t test", "r reload", "esc back"}
}

// forgesLines draws :forges as height lines of width cells.
func (chatModel model) forgesLines(width, height int) []string {
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	var lines []string
	if chatModel.forgesView.form != nil {
		lines = chatModel.forgeFormContent(inner)
	} else {
		lines = chatModel.forgesContent(inner, height)
	}
	for index := range lines {
		lines[index] = margin + fitLine(lines[index], inner) + margin
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) forgesContent(width, height int) []string {
	view := chatModel.forgesView
	lines := []string{lipgloss.NewStyle().Bold(true).Render("Forges") + dimStyle.Render(" · "+view.list.Location)}
	if view.loadErr != "" {
		for _, line := range wrapText(view.loadErr, width) {
			lines = append(lines, errorStyle.Render(line))
		}
		lines = append(lines, dimStyle.Render("read-only until the file is fixed: r reloads it"))
	}
	lines = append(lines, "")
	switch {
	case !view.loaded:
		return append(lines, dimStyle.Render("loading…"))
	case view.loadErr != "":
		return lines
	case len(view.list.Forges) == 0:
		return append(lines, dimStyle.Render("no forges: a adds one"))
	}
	hostWidth, typeWidth, tokenWidth := 0, 0, 0
	for _, listing := range view.list.Forges {
		hostWidth = max(hostWidth, lipgloss.Width(listing.Entry.Host))
		typeWidth = max(typeWidth, lipgloss.Width(string(listing.Entry.Type)))
		tokenWidth = max(tokenWidth, lipgloss.Width(tokenSourceText(listing)))
	}
	now := time.Now()
	var rows []string
	for index, listing := range view.list.Forges {
		entry := listing.Entry
		columns := fmt.Sprintf("%-*s  %-*s  %-*s", hostWidth, entry.Host, typeWidth, entry.Type, tokenWidth, tokenSourceText(listing))
		result := chatModel.forgeCheckText(view.checks[strings.ToLower(entry.Host)], now)
		if index == view.selected {
			rows = append(rows, selectedStyle.Render(fitLine(columns+"  "+ansiStrip(result), width)))
		} else {
			rows = append(rows, columns+"  "+result)
		}
		if entry.URL != "" && index == view.selected {
			rows = append(rows, dimStyle.Render("  "+entry.URL))
		}
	}
	if host := view.deleting; host != "" {
		rows = append(rows, "", warningStyle.Render("delete "+host+"? y/n"))
	}
	listHeight := max(height-len(lines), 1)
	offset := max(min(view.selected-listHeight+1, len(rows)-listHeight), 0)
	return append(lines, rows[offset:min(len(rows), offset+listHeight)]...)
}

func tokenSourceText(listing domain.ForgeListing) string {
	switch listing.Entry.TokenSource {
	case domain.TokenPlain:
		return "token"
	case domain.TokenFromCommand:
		return "command"
	}
	if listing.TokenVariable == "" {
		return "none"
	}
	return "env " + listing.TokenVariable
}

func (chatModel model) forgeCheckText(check forgeCheck, now time.Time) string {
	switch {
	case check.running:
		return chatModel.spinner.View() + dimStyle.Render(" testing…")
	case check.err != "":
		return errorStyle.Render("✗ " + check.err)
	case check.access.Outcome == "":
		return ""
	}
	text := forgeAccessText(check.access, now)
	switch check.access.Severity(now) {
	case domain.AccessGood:
		return doneStyle.Render("✓ " + text)
	case domain.AccessWarning:
		return warningStyle.Render("⚠ " + text)
	}
	return errorStyle.Render("✗ " + text)
}

// forgeAccessText is a test's result without its mark, e.g. "can post
// reviews on group/repo (Maintainer, api, expires 2026-12-31)".
func forgeAccessText(access domain.ForgeAccess, now time.Time) string {
	var details []string
	if access.Role != "" {
		details = append(details, access.Role)
	}
	details = append(details, access.Scopes...)
	if !access.ExpiresAt.IsZero() {
		expiry := "expires " + access.ExpiresAt.Format(time.DateOnly)
		if access.ExpiresSoon(now) {
			expiry += fmt.Sprintf(" (in %d days)", max(int(access.ExpiresAt.Sub(now).Hours()/24), 0))
		}
		details = append(details, expiry)
	}
	withDetails := func(text string) string {
		if len(details) > 0 {
			text += " (" + strings.Join(details, ", ") + ")"
		}
		if access.Detail != "" {
			text += " · " + access.Detail
		}
		return text
	}
	switch access.Outcome {
	case domain.AccessCanPost:
		return withDetails("can post reviews on " + access.Project)
	case domain.AccessTokenValid:
		return withDetails("token valid")
	case domain.AccessReadOnly:
		text := "read only: " + access.Detail
		access.Detail = ""
		if access.Project != "" {
			text += " on " + access.Project
		}
		return withDetails(text)
	case domain.AccessNoToken:
		return "no token (" + access.Detail + ")"
	case domain.AccessTokenRejected:
		if access.Detail != "" {
			return "token rejected: " + access.Detail
		}
		return "token rejected"
	case domain.AccessMissingScope, domain.AccessNoRepo:
		return access.Detail
	}
	return "test failed: " + access.Detail
}

func (chatModel model) forgeFormContent(width int) []string {
	form := chatModel.forgesView.form
	title := "Add forge"
	if form.replacing != "" {
		title = "Edit " + form.replacing
	}
	lines := []string{
		lipgloss.NewStyle().Bold(true).Render(title) + dimStyle.Render(" · "+chatModel.forgesView.list.Location),
		"",
	}
	cursor := ghostStyle.Reverse(true).Render(" ")
	row := func(field int, label, value, hint string) {
		marker := "  "
		labelText := fmt.Sprintf("%-14s", label)
		if form.field == field {
			marker = colonStyle.Render("> ")
			labelText = lipgloss.NewStyle().Bold(true).Render(labelText)
			if field == formHost || field == formURL || field == formTokenValue {
				value += cursor
			}
		}
		line := marker + labelText + value
		if hint != "" {
			line += "  " + dimStyle.Render(hint)
		}
		lines = append(lines, line)
	}
	row(formHost, "host", form.host, "as the git remote names it")
	forgeType := string(form.forgeType)
	if forgeType == "" {
		forgeType = dimStyle.Render("choose")
	}
	row(formType, "type", "‹ "+forgeType+" ›", "forgejo (also Gitea) or gitlab")
	row(formURL, "url", form.url, "optional, default https://<host>")
	row(formTokenSource, "token from", "‹ "+tokenSourceLabel(form.tokenSource)+" ›", "")
	switch form.tokenSource {
	case domain.TokenFromCommand:
		row(formTokenValue, "command", form.tokenValues[domain.TokenFromCommand], "e.g. glab config get token --host <host>")
	case domain.TokenPlain:
		masked := strings.Repeat("•", len([]rune(form.tokenValues[domain.TokenPlain])))
		row(formTokenValue, "token", masked, "kept in the file, which becomes mode 0600")
	default:
		lines = append(lines, "  "+dimStyle.Render(envHint(form.forgeType)))
	}
	if form.saving {
		lines = append(lines, "", dimStyle.Render("saving…"))
	}
	if form.err != "" {
		lines = append(lines, "")
		for _, line := range wrapText(form.err, width) {
			lines = append(lines, errorStyle.Render(line))
		}
	}
	return lines
}

func tokenSourceLabel(source domain.TokenSourceKind) string {
	switch source {
	case domain.TokenFromCommand:
		return "command"
	case domain.TokenPlain:
		return "plain token"
	}
	return "environment"
}

func envHint(forgeType domain.ForgeType) string {
	switch forgeType {
	case domain.ForgeForgejo:
		return "the token comes from $FORGEJO_TOKEN, else $FORGEJO_ACCESS_TOKEN"
	case domain.ForgeGitLab:
		return "the token comes from $GITLAB_TOKEN"
	}
	return "the token comes from the type's environment variable"
}
