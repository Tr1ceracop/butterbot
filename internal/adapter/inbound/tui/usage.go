package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// contextStyle colours a share of a context window or rate limit: green
// while low, yellow from 20%, red above half.
func contextStyle(percent int) lipgloss.Style {
	switch {
	case percent > 50:
		return errorStyle
	case percent >= 20:
		return warningStyle
	}
	return doneStyle
}

// contextLabel reads like "12% 24k/200k", or "24k" while the window is
// unknown.
func contextLabel(usage domain.ContextUsage) string {
	if !usage.WindowKnown() {
		return tokenCount(usage.UsedTokens)
	}
	return fmt.Sprintf("%d%% %s/%s", usage.Percent(), tokenCount(usage.UsedTokens), tokenCount(usage.WindowTokens))
}

func styledContext(usage domain.ContextUsage) string {
	if !usage.WindowKnown() {
		return statusStyle.Render(contextLabel(usage))
	}
	return contextStyle(usage.Percent()).Render(contextLabel(usage))
}

func tokenCount(tokens int) string {
	if tokens >= 1_000_000 {
		return strings.Replace(fmt.Sprintf("%.1fM", float64(tokens)/1_000_000), ".0M", "M", 1)
	}
	return fmt.Sprintf("%dk", (tokens+500)/1000)
}

// headerContext is the shown agent's context for the header, with the
// separator before what follows it; empty until the agent reports it.
func (chatModel model) headerContext() string {
	usage, known := chatModel.contexts[chatModel.agent]
	if !known {
		return ""
	}
	return styledContext(usage) + statusStyle.Render(" · ")
}

func (chatModel *model) openUsage() {
	chatModel.agentsView = agentsView{}
	chatModel.usageOpen = true
	chatModel.pane.focused = false
}

func (chatModel *model) handleUsageKey(keystroke string) {
	switch keystroke {
	case "esc", "q":
		chatModel.usageOpen = false
	}
}

// usageLines draws :usage as height lines of width cells.
func (chatModel model) usageLines(width, height int) []string {
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	lines := chatModel.usageContent(time.Now())
	for index := range lines {
		lines[index] = margin + fitLine(lines[index], inner) + margin
	}
	return fitBlock(lines, width, height)
}

func (chatModel model) usageContent(now time.Time) []string {
	title := lipgloss.NewStyle().Bold(true)
	lines := []string{title.Render("Usage"), "", title.Render("Context")}
	handles := chatModel.transcript.agentHandles()
	nameWidth := len(mainAgentHandle)
	for agentID := range chatModel.contexts {
		nameWidth = max(nameWidth, len(handles[agentID]))
	}
	row := func(name, value string) string {
		return fmt.Sprintf("  %-*s  %s", nameWidth, name, value)
	}
	if usage, known := chatModel.contexts[""]; known {
		lines = append(lines, row(mainAgentHandle, styledContext(usage)))
	} else {
		lines = append(lines, row(mainAgentHandle, dimStyle.Render("not reported yet")))
	}
	for _, agentRow := range chatModel.transcript.agentRows() {
		if usage, known := chatModel.contexts[agentRow.agentID]; known && agentRow.agentID != "" {
			lines = append(lines, row(agentRow.handle, styledContext(usage)))
		}
	}

	turns := chatModel.chat.Turns()
	var cost float64
	var duration time.Duration
	for _, turn := range turns {
		cost += turn.CostUSD
		duration += turn.Duration
	}
	lines = append(lines, "", title.Render("Session"),
		fmt.Sprintf("  %-9s %d", "turns", len(turns)),
		fmt.Sprintf("  %-9s $%.2f", "cost", cost),
		fmt.Sprintf("  %-9s %s", "duration", duration.Round(time.Second)))

	lines = append(lines, "", title.Render("Rate limits"))
	if len(chatModel.rateLimits) == 0 {
		lines = append(lines, dimStyle.Render("  not reported yet"))
	}
	for _, limit := range chatModel.rateLimits {
		percent := int(limit.Utilization*100 + 0.5)
		line := fmt.Sprintf("  %-9s ", windowName(limit.Window)) + contextStyle(percent).Render(fmt.Sprintf("%3d%%", percent))
		if !limit.ResetsAt.IsZero() && limit.ResetsAt.After(now) {
			line += dimStyle.Render(" · resets in " + hoursAndMinutes(limit.ResetsAt.Sub(now)))
		}
		lines = append(lines, line)
	}
	return lines
}

func hoursAndMinutes(duration time.Duration) string {
	minutes := int(duration.Round(time.Minute) / time.Minute)
	switch {
	case minutes >= 24*60:
		return fmt.Sprintf("%dd %dh", minutes/(24*60), minutes%(24*60)/60)
	case minutes >= 60:
		return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	}
	return fmt.Sprintf("%dm", minutes)
}

// windowName reads like "5-hour" or "7-day".
func windowName(window time.Duration) string {
	day := 24 * time.Hour
	if window >= day && window%day == 0 {
		return fmt.Sprintf("%d-day", window/day)
	}
	return fmt.Sprintf("%d-hour", window/time.Hour)
}
