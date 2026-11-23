package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// mcpView is the :mcps list, shown instead of the chat.
type mcpView struct {
	open     bool
	selected int
	servers  []domain.MCPServer
	loading  bool
	loadErr  string
	// reconnecting holds the servers being reconnected; "" stands for all.
	reconnecting map[string]bool
	// expanded holds the names of the servers whose tools are shown.
	expanded map[string]bool
	// signIn is shown instead of the list while the user signs in.
	signIn *mcpSignIn
	// signIns counts the sign-ins started, so a poll of an earlier one stops.
	signIns int
}

type mcpSignIn struct {
	number int
	server string
	domain.MCPSignIn
	browserErr string
	// redirect is the address the user pastes from the browser.
	redirect string
	waiting  bool
	err      string
}

type mcpServersLoadedMsg struct {
	servers []domain.MCPServer
	err     error
}

type mcpReconnectedMsg struct {
	// server is "" for a reload of all servers.
	server  string
	servers []domain.MCPServer
	err     error
}

type mcpSignInStartedMsg struct {
	server string
	signIn domain.MCPSignIn
	err    error
}

type mcpSignInFinishedMsg struct {
	server string
	err    error
}

type mcpPollMsg struct {
	signIn int
}

func (chatModel *model) openMCP() tea.Cmd {
	if !chatModel.chat.Capabilities().MCPServers {
		chatModel.notice = "the agent cannot list its MCP servers"
		return nil
	}
	chatModel.closeViews()
	chatModel.mcpView.open = true
	chatModel.pane.focused = false
	return chatModel.loadMCPServers()
}

// runMCPCommand runs :mcps with its argument.
func (chatModel *model) runMCPCommand(argument string) tea.Cmd {
	switch argument {
	case "":
		return chatModel.openMCP()
	case "reload":
		open := chatModel.openMCP()
		if open == nil && !chatModel.mcpView.open {
			return nil
		}
		return tea.Batch(open, chatModel.reconnectMCP(""))
	}
	chatModel.notice = ":mcps or :mcps reload"
	return nil
}

// loadMCPServers asks anew each time: servers still connecting change
// their state while the list is open.
func (chatModel *model) loadMCPServers() tea.Cmd {
	view := &chatModel.mcpView
	if view.loading || chatModel.stopped {
		return nil
	}
	view.loading, view.loadErr = true, ""
	chat, ctx := chatModel.chat, chatModel.ctx
	return func() tea.Msg {
		servers, err := chat.MCPServers(ctx)
		return mcpServersLoadedMsg{servers: servers, err: err}
	}
}

func (chatModel *model) mcpServersLoaded(msg mcpServersLoadedMsg) {
	view := &chatModel.mcpView
	view.loading = false
	if msg.err != nil {
		view.loadErr = msg.err.Error()
		return
	}
	chatModel.showMCPServers(msg.servers)
}

func (chatModel *model) showMCPServers(servers []domain.MCPServer) {
	view := &chatModel.mcpView
	view.servers = servers
	if view.servers == nil {
		view.servers = []domain.MCPServer{}
	}
	view.selected = min(view.selected, max(len(view.servers)-1, 0))
	if signIn := view.signIn; signIn != nil {
		for _, server := range view.servers {
			if server.Name == signIn.server && server.Status == domain.MCPConnected {
				view.signIn = nil
				chatModel.notice = server.Name + " connected"
			}
		}
	}
}

// reconnectMCP reconnects a server, or all for "", which reads their
// configuration anew.
func (chatModel *model) reconnectMCP(server string) tea.Cmd {
	view := &chatModel.mcpView
	if chatModel.stopped || view.reconnecting[server] || view.reconnecting[""] {
		return nil
	}
	if view.reconnecting == nil {
		view.reconnecting = map[string]bool{}
	}
	view.reconnecting[server] = true
	chat, ctx := chatModel.chat, chatModel.ctx
	return func() tea.Msg {
		if server == "" {
			servers, err := chat.ReloadMCPServers(ctx)
			return mcpReconnectedMsg{servers: servers, err: err}
		}
		if err := chat.ReconnectMCPServer(ctx, server); err != nil {
			return mcpReconnectedMsg{server: server, err: err}
		}
		servers, err := chat.MCPServers(ctx)
		return mcpReconnectedMsg{server: server, servers: servers, err: err}
	}
}

func (chatModel *model) mcpReconnected(msg mcpReconnectedMsg) {
	view := &chatModel.mcpView
	delete(view.reconnecting, msg.server)
	if msg.servers != nil {
		chatModel.showMCPServers(msg.servers)
	}
	if msg.server == "" && msg.servers != nil {
		chatModel.notice = mcpReloadSummary(msg.servers)
		return
	}
	if msg.err != nil {
		if signIn := view.signIn; signIn != nil && signIn.server == msg.server {
			signIn.waiting, signIn.err = false, msg.err.Error()
			return
		}
		chatModel.notice = strings.ReplaceAll(msg.err.Error(), "\n", "; ")
		return
	}
	if view.signIn == nil {
		chatModel.notice = "reconnected " + msg.server
	}
}

// mcpReloadSummary counts the states after a reload; the list shows each
// server's error.
func mcpReloadSummary(servers []domain.MCPServer) string {
	counts := map[domain.MCPStatus]int{}
	for _, server := range servers {
		counts[server.Status]++
	}
	summary := fmt.Sprintf("reloaded: %d connected", counts[domain.MCPConnected])
	if count := counts[domain.MCPNeedsAuth]; count > 0 {
		summary += fmt.Sprintf(", %d need sign-in", count)
	}
	if count := counts[domain.MCPFailed]; count > 0 {
		summary += fmt.Sprintf(", %d failed", count)
	}
	return summary
}

func (chatModel *model) startMCPSignIn(server string) tea.Cmd {
	if chatModel.stopped {
		return nil
	}
	chat, ctx := chatModel.chat, chatModel.ctx
	chatModel.notice = "signing in to " + server + "…"
	return func() tea.Msg {
		signIn, err := chat.SignInMCPServer(ctx, server)
		return mcpSignInStartedMsg{server: server, signIn: signIn, err: err}
	}
}

func (chatModel *model) mcpSignInStarted(msg mcpSignInStartedMsg) tea.Cmd {
	view := &chatModel.mcpView
	chatModel.notice = ""
	switch {
	case msg.err != nil:
		chatModel.notice = "sign in to " + msg.server + ": " + msg.err.Error()
		return nil
	case msg.signIn.URL == "":
		chatModel.notice = msg.server + " needs no sign-in"
		return chatModel.reconnectMCP(msg.server)
	}
	view.signIns++
	signIn := &mcpSignIn{number: view.signIns, server: msg.server, MCPSignIn: msg.signIn}
	if err := chatModel.openURL(msg.signIn.URL); err != nil {
		signIn.browserErr = err.Error()
	}
	view.signIn = signIn
	if !signIn.AwaitsRedirect {
		return nil
	}
	return chatModel.pollMCPSignIn(signIn.number)
}

func (chatModel *model) pollMCPSignIn(number int) tea.Cmd {
	return tea.Tick(chatModel.mcpPollInterval, func(time.Time) tea.Msg { return mcpPollMsg{signIn: number} })
}

func (chatModel *model) mcpPolled(msg mcpPollMsg) tea.Cmd {
	signIn := chatModel.mcpView.signIn
	if signIn == nil || signIn.number != msg.signIn || chatModel.stopped {
		return nil
	}
	return tea.Batch(chatModel.loadMCPServers(), chatModel.pollMCPSignIn(msg.signIn))
}

func (chatModel *model) mcpSignInFinished(msg mcpSignInFinishedMsg) tea.Cmd {
	signIn := chatModel.mcpView.signIn
	if signIn == nil || signIn.server != msg.server {
		return nil
	}
	signIn.waiting = false
	if msg.err != nil {
		signIn.err = msg.err.Error()
		return nil
	}
	return chatModel.loadMCPServers()
}

// handleMCPSignInKey edits the pasted redirect address; enter hands it to
// the agent, or, for a sign-in the agent hears nothing of, reconnects.
func (chatModel *model) handleMCPSignInKey(msg tea.KeyPressMsg) tea.Cmd {
	signIn := chatModel.mcpView.signIn
	switch msg.String() {
	case "esc":
		chatModel.mcpView.signIn = nil
		return chatModel.loadMCPServers()
	case "enter":
		redirect := strings.TrimSpace(signIn.redirect)
		if signIn.waiting {
			return nil
		}
		signIn.err = ""
		if redirect == "" {
			if signIn.AwaitsRedirect {
				return nil
			}
			signIn.waiting = true
			return chatModel.reconnectMCP(signIn.server)
		}
		signIn.waiting = true
		chat, ctx, server := chatModel.chat, chatModel.ctx, signIn.server
		return func() tea.Msg {
			return mcpSignInFinishedMsg{server: server, err: chat.FinishMCPSignIn(ctx, server, redirect)}
		}
	case "backspace":
		runes := []rune(signIn.redirect)
		if len(runes) > 0 {
			signIn.redirect = string(runes[:len(runes)-1])
		}
	case "ctrl+u":
		signIn.redirect = ""
	default:
		if signIn.AwaitsRedirect {
			signIn.redirect += msg.Text
		}
	}
	return nil
}

func (chatModel *model) pasteMCPRedirect(content string) {
	if signIn := chatModel.mcpView.signIn; signIn != nil && signIn.AwaitsRedirect {
		signIn.redirect += strings.TrimSpace(content)
	}
}

func (chatModel *model) handleMCPKey(msg tea.KeyPressMsg) tea.Cmd {
	view := &chatModel.mcpView
	if view.signIn != nil {
		return chatModel.handleMCPSignInKey(msg)
	}
	last := len(view.servers) - 1
	var selected *domain.MCPServer
	if view.selected <= last {
		selected = &view.servers[view.selected]
	}
	switch msg.String() {
	case "j", "down":
		view.selected = min(view.selected+1, max(last, 0))
	case "k", "up":
		view.selected = max(view.selected-1, 0)
	case "g", "home":
		view.selected = 0
	case "G", "end":
		view.selected = max(last, 0)
	case "enter", "space", " ":
		if selected == nil {
			return nil
		}
		if view.expanded == nil {
			view.expanded = map[string]bool{}
		}
		view.expanded[selected.Name] = !view.expanded[selected.Name]
	case "r":
		return chatModel.loadMCPServers()
	case "c":
		if selected != nil {
			return chatModel.reconnectMCP(selected.Name)
		}
	case "a":
		if selected != nil {
			return chatModel.startMCPSignIn(selected.Name)
		}
	case "esc", "q":
		view.open = false
	}
	return nil
}

// openInBrowser runs $BROWSER, else the desktop's opener, without waiting
// for it.
func openInBrowser(url string) error {
	var command *exec.Cmd
	switch browser := os.Getenv("BROWSER"); {
	case browser != "":
		argv := strings.Fields(browser)
		command = exec.Command(argv[0], append(argv[1:], url)...)
	case runtime.GOOS == "darwin":
		command = exec.Command("open", url)
	case runtime.GOOS == "linux" || runtime.GOOS == "freebsd":
		command = exec.Command("xdg-open", url)
	default:
		return errors.New("no browser known on " + runtime.GOOS + ": set $BROWSER")
	}
	if err := command.Start(); err != nil {
		return err
	}
	go func() { _ = command.Wait() }()
	return nil
}

// mcpLines draws :mcps as height lines of width cells.
func (chatModel model) mcpLines(width, height int) []string {
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	var lines []string
	if chatModel.mcpView.signIn != nil {
		lines = chatModel.mcpSignInContent(inner)
	} else {
		lines = chatModel.mcpContent(inner, height)
	}
	for index := range lines {
		lines[index] = margin + fitLine(lines[index], inner) + margin
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) mcpSignInContent(width int) []string {
	signIn := chatModel.mcpView.signIn
	lines := []string{lipgloss.NewStyle().Bold(true).Render("Sign in to " + signIn.server), ""}
	if signIn.browserErr != "" {
		lines = append(lines, warningStyle.Render("could not open a browser: "+signIn.browserErr), "Open this address to sign in:")
	} else {
		lines = append(lines, "Opened your browser to sign in. If it did not open, this is the address:")
	}
	for _, line := range wrapText(signIn.URL, width) {
		lines = append(lines, toolStyle.Render(line))
	}
	lines = append(lines, "")
	if signIn.AwaitsRedirect {
		lines = append(lines,
			dimStyle.Render("Waiting for the sign-in…"),
			"",
			"If the browser ends on a page that does not load, e.g. as the agent runs in a sandbox,",
			"paste that page's address here and press enter:",
		)
		field := colonStyle.Render("> ") + signIn.redirect + ghostStyle.Reverse(true).Render(" ")
		lines = append(lines, field)
	} else {
		lines = append(lines, "Finish signing in in the browser, then press enter to reconnect "+signIn.server+".")
	}
	if signIn.waiting {
		lines = append(lines, "", dimStyle.Render("connecting…"))
	}
	if signIn.err != "" {
		lines = append(lines, "")
		for _, line := range wrapText(signIn.err, width) {
			lines = append(lines, errorStyle.Render(line))
		}
	}
	return lines
}

func (chatModel model) mcpContent(width, height int) []string {
	view := chatModel.mcpView
	title := lipgloss.NewStyle().Bold(true).Render("MCP servers")
	if view.servers != nil {
		connected := 0
		for _, server := range view.servers {
			if server.Status == domain.MCPConnected {
				connected++
			}
		}
		title += dimStyle.Render(fmt.Sprintf(" · %d of %d connected", connected, len(view.servers)))
	}
	switch {
	case view.reconnecting[""]:
		title += dimStyle.Render(" · reloading…")
	case view.loading && view.servers != nil:
		title += dimStyle.Render(" · refreshing…")
	}
	lines := []string{title}
	if view.loadErr != "" {
		lines = append(lines, errorStyle.Render(view.loadErr))
	}
	lines = append(lines, "")
	switch {
	case view.servers == nil && view.loadErr != "":
		return lines
	case view.servers == nil && chatModel.stopped:
		return append(lines, dimStyle.Render("the agent stopped"))
	case view.servers == nil:
		return append(lines, dimStyle.Render("loading…"))
	case len(view.servers) == 0:
		return append(lines, dimStyle.Render("the agent has no MCP servers"))
	}

	nameWidth, stateWidth := 0, 0
	for _, server := range view.servers {
		nameWidth = max(nameWidth, lipgloss.Width(server.Name))
		stateWidth = max(stateWidth, lipgloss.Width(chatModel.mcpStateText(server)))
	}
	var rows []string
	selectedFirst, selectedLast := 0, 0
	for index, server := range view.servers {
		if index == view.selected {
			selectedFirst = len(rows)
		}
		mark, style := mcpStatusMark(server.Status)
		state := fmt.Sprintf("%-*s", stateWidth, chatModel.mcpStateText(server))
		row := fmt.Sprintf("%s %-*s  %s  %s", mark, nameWidth, server.Name, state, mcpDetails(server))
		if index == view.selected {
			rows = append(rows, selectedStyle.Render(fitLine(row, width)))
		} else {
			rows = append(rows, style.Render(mark)+fmt.Sprintf(" %-*s  ", nameWidth, server.Name)+style.Render(state)+"  "+dimStyle.Render(mcpDetails(server)))
		}
		if view.expanded[server.Name] {
			indent := strings.Repeat(" ", 4)
			for _, line := range mcpExpansion(server, max(width-len(indent), 1)) {
				rows = append(rows, indent+line)
			}
		}
		if index == view.selected {
			selectedLast = len(rows) - 1
		}
	}
	listHeight := max(height-len(lines), 1)
	offset := min(max(selectedLast-listHeight+1, 0), selectedFirst)
	return append(lines, rows[offset:min(len(rows), offset+listHeight)]...)
}

func mcpStatusMark(status domain.MCPStatus) (string, lipgloss.Style) {
	switch status {
	case domain.MCPConnected:
		return "●", doneStyle
	case domain.MCPPending:
		return "◌", warningStyle
	case domain.MCPNeedsAuth:
		return "!", warningStyle
	case domain.MCPFailed:
		return "✗", errorStyle
	}
	return "○", dimStyle
}

func (chatModel model) mcpStateText(server domain.MCPServer) string {
	if chatModel.mcpView.reconnecting[server.Name] {
		return "reconnecting"
	}
	switch server.Status {
	case domain.MCPPending:
		return "connecting"
	case domain.MCPNeedsAuth:
		return "needs auth"
	}
	return string(server.Status)
}

func mcpDetails(server domain.MCPServer) string {
	var details []string
	for _, detail := range []string{server.Scope, server.Transport} {
		if detail != "" {
			details = append(details, detail)
		}
	}
	if version := server.Version; version != "" {
		if version[0] >= '0' && version[0] <= '9' {
			version = "v" + version
		}
		details = append(details, version)
	}
	switch len(server.Tools) {
	case 0:
	case 1:
		details = append(details, "1 tool")
	default:
		details = append(details, fmt.Sprintf("%d tools", len(server.Tools)))
	}
	return strings.Join(details, " · ")
}

// mcpExpansion is what enter shows below a server: why it failed and its
// tools.
func mcpExpansion(server domain.MCPServer, width int) []string {
	var lines []string
	if server.Error != "" {
		for _, line := range wrapText(server.Error, width) {
			lines = append(lines, errorStyle.Render(line))
		}
	}
	if len(server.Tools) == 0 {
		if server.Error == "" {
			lines = append(lines, dimStyle.Render("no tools"))
		}
		return lines
	}
	for _, line := range wrapText(strings.Join(server.Tools, ", "), width) {
		lines = append(lines, dimStyle.Render(line))
	}
	return lines
}
