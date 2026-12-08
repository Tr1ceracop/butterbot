package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// mergeRequestPicker lists the open merge requests found for HEAD over
// the review page's body, to choose the one whose features the page gets.
type mergeRequestPicker struct {
	choice int
	// choosing is set while the chosen one's review is read.
	choosing bool
}

type mergeRequestChosenMsg struct {
	// from is the review the choice was made on.
	from   port.BranchReview
	review port.BranchReview
	err    error
}

func chooseMergeRequestCmd(ctx context.Context, review port.BranchReview, index int) tea.Cmd {
	return func() tea.Msg {
		chosen, err := review.ChooseMergeRequest(ctx, index)
		return mergeRequestChosenMsg{from: review, review: chosen, err: err}
	}
}

// candidateIndex is the position of mergeRequest among the review's
// candidates, -1 when it is none of them.
func candidateIndex(review port.BranchReview, mergeRequest *domain.MergeRequest) int {
	if mergeRequest == nil {
		return -1
	}
	for index, candidate := range review.MergeRequestCandidates() {
		found := candidate.MergeRequest
		if found.Forge == mergeRequest.Forge && found.APIBase == mergeRequest.APIBase && found.Project == mergeRequest.Project && found.Number == mergeRequest.Number {
			return index
		}
	}
	return -1
}

// openMergeRequestPicker shows the picker on the merge request shown, or
// on the first candidate.
func (chatModel *model) openMergeRequestPicker() {
	page := &chatModel.reviewPage
	candidates := page.review.MergeRequestCandidates()
	if len(candidates) < 2 {
		chatModel.notice = "no other open MR for HEAD"
		return
	}
	if page.selection.active() {
		chatModel.notice = "finish or cancel the selection first"
		return
	}
	choice := 0
	if mergeRequest, known := page.mergeRequest(); known {
		choice = max(candidateIndex(page.review, &mergeRequest), 0)
	}
	page.picker = &mergeRequestPicker{choice: choice}
}

func (chatModel *model) handleMergeRequestPickerKey(keystroke string) tea.Cmd {
	page := &chatModel.reviewPage
	picker := page.picker
	if picker.choosing {
		return nil
	}
	count := len(page.review.MergeRequestCandidates())
	switch keystroke {
	case "j", "down":
		picker.choice = clamp(picker.choice+1, count)
	case "k", "up":
		picker.choice = clamp(picker.choice-1, count)
	case "g", "home":
		picker.choice = 0
	case "G", "end":
		picker.choice = max(count-1, 0)
	case "enter":
		if mergeRequest, known := page.mergeRequest(); known && candidateIndex(page.review, &mergeRequest) == picker.choice {
			page.picker = nil
			return nil
		}
		picker.choosing = true
		return chooseMergeRequestCmd(chatModel.ctx, page.review, picker.choice)
	case "esc", "q":
		page.picker = nil
		if _, known := page.mergeRequest(); !known {
			page.withoutMergeRequest = true
		}
	}
	return nil
}

// mergeRequestChosen shows the review with the chosen merge request, from
// its first range on, as its target and so its ranges may differ.
func (chatModel *model) mergeRequestChosen(msg mergeRequestChosenMsg) tea.Cmd {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.from {
		return nil
	}
	if msg.err != nil {
		if page.picker != nil {
			page.picker.choosing = false
		}
		chatModel.notice = "choose MR: " + msg.err.Error()
		return nil
	}
	if page.selection.active() {
		chatModel.dropComment(&page.selection)
	}
	*page = reviewPage{open: true, repo: page.repo, sideBySide: page.sideBySide, drawerOpen: page.drawerOpen, asked: page.asked, tab: page.tab, tabKept: page.tabKept}
	return chatModel.showReview(msg.review)
}

func (chatModel model) mergeRequestPickerLines(width, height int) []string {
	page := chatModel.reviewPage
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	escape := "esc reviews without MR features"
	if _, known := page.mergeRequest(); known {
		escape = "esc keeps the MR shown"
	}
	lines := []string{
		lipgloss.NewStyle().Bold(true).Render("Review: choose a merge request"),
		dimStyle.Render(fmt.Sprintf("Open MRs for %s: enter attaches one, %s.", page.headName(), escape)),
		"",
	}
	candidates := page.review.MergeRequestCandidates()
	listHeight := max(height-len(lines), 1)
	choice := page.picker.choice
	offset := max(choice-listHeight+1, 0)
	for index := offset; index < min(len(candidates), offset+listHeight); index++ {
		lines = append(lines, candidateLine(candidates[index], index == choice, page.picker.choosing, inner))
	}
	for index := range lines {
		lines[index] = margin + fitLine(lines[index], inner) + margin
	}
	return fitBlock(lines, width, height)
}

// candidateLine is a picker row: number, title, source → target, author
// and how HEAD relates to the merge request's head.
func candidateLine(candidate domain.MergeRequestCandidate, selected, choosing bool, width int) string {
	mergeRequest := candidate.MergeRequest
	relation := candidateRelation(candidate.Comparison)
	if selected && choosing {
		relation = "reading…"
	}
	details := " · " + mergeRequest.SourceBranch + " → " + mergeRequest.TargetBranch + " · @" + mergeRequest.Author
	if selected {
		plain := "  " + mergeRequestLabel(mergeRequest) + " " + mergeRequest.Title + details
		if relation != "" {
			plain += " · " + relation
		}
		return selectedStyle.Render(fitLine(plain, width))
	}
	line := "  " + toolStyle.Render(mergeRequestLabel(mergeRequest)) + " " + mergeRequest.Title + dimStyle.Render(details)
	switch candidate.Comparison.Relation {
	case domain.HeadPushed:
		line += dimStyle.Render(" · ") + statusStyle.Render(relation)
	case domain.HeadUnknown:
	default:
		line += dimStyle.Render(" · ") + warningStyle.Render(relation)
	}
	return line
}

func candidateRelation(comparison domain.HeadComparison) string {
	switch comparison.Relation {
	case domain.HeadPushed:
		return "at HEAD"
	case domain.HeadBehind:
		return fmt.Sprintf("%d %s ahead", comparison.Behind, plural(comparison.Behind, "commit", "commits"))
	case domain.HeadAhead:
		return fmt.Sprintf("%d %s behind HEAD", len(comparison.Unpushed), plural(len(comparison.Unpushed), "commit", "commits"))
	case domain.HeadDiverged:
		return "diverged"
	case domain.HeadNotFetched:
		return "not fetched"
	}
	return ""
}

// headName names what is checked out: the branch, or the detached commit.
func (page reviewPage) headName() string {
	history := page.history()
	if history.Repo.Branch == "" {
		return "detached at " + shortSHA(history.Head)
	}
	return history.Repo.Branch
}

// noMergeRequestReason says in a few words why the page has no MR features.
func (page reviewPage) noMergeRequestReason(err error) string {
	host := "the forge"
	var hostError *domain.ForgeHostError
	if errors.As(err, &hostError) {
		host = hostError.Host
	}
	switch {
	case errors.Is(err, domain.ErrMergeRequestNotChosen):
		count := 0
		if page.review != nil {
			count = len(page.review.MergeRequestCandidates())
		}
		return fmt.Sprintf("%d open MRs for HEAD: M chooses one", count)
	case errors.Is(err, domain.ErrNoMergeRequest) && page.history().Repo.Branch == "" && page.history().Head != "":
		return "no open MR at " + shortSHA(page.history().Head)
	case errors.Is(err, domain.ErrNoMergeRequest):
		return "no open MR"
	case errors.Is(err, domain.ErrForgeConfig):
		return "no MR features: " + err.Error()
	case errors.Is(err, domain.ErrUnknownForge) && hostError != nil:
		return "no MR features: " + host + " not in forges.json (:forges)"
	case errors.Is(err, domain.ErrUnknownForge):
		return "no MR features: no forge remote"
	case errors.Is(err, domain.ErrNoForgeToken):
		return "no MR features: no token for " + host + " (:forges)"
	case errors.Is(err, domain.ErrForgeAuth):
		return "no MR features: token for " + host + " rejected (:forges)"
	}
	return "no MR features: " + err.Error()
}
