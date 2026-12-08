package tui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const (
	commentPlaceholder = "Comment on the selected lines…"
	summaryPlaceholder = "Summary of the review (optional)…"
)

// submitDialog publishes the user's review on the forge: its drafts
// with a verdict and a summary, which is written in the model's
// commentInput.
type submitDialog struct {
	verdict    domain.ReviewVerdict
	submitting bool
	err        error
}

var verdictLabels = []struct {
	verdict domain.ReviewVerdict
	label   string
}{
	{domain.VerdictComment, "comment"},
	{domain.VerdictApprove, "approve"},
	{domain.VerdictRequestChanges, "request changes"},
}

type reviewSubmittedMsg struct {
	review port.BranchReview
	count  int
	err    error
}

func (chatModel *model) openSubmit() {
	page := &chatModel.reviewPage
	if _, err := page.review.MergeRequest(); err != nil {
		chatModel.notice = page.noMergeRequestReason(err)
		return
	}
	if page.selection.active() {
		chatModel.notice = "finish or cancel the selection first"
		return
	}
	if page.forgeBusy != "" {
		chatModel.notice = "wait: " + page.forgeBusy
		return
	}
	page.submit = &submitDialog{}
	chatModel.commentInput.Reset()
	chatModel.commentInput.Placeholder = summaryPlaceholder
	chatModel.commentInput.Focus()
}

func (chatModel *model) closeSubmit() {
	if chatModel.reviewPage.submit == nil {
		return
	}
	chatModel.reviewPage.submit = nil
	chatModel.inserting = false
	chatModel.commentInput.Reset()
	chatModel.commentInput.Blur()
}

func (chatModel *model) handleSubmitKey(msg tea.KeyPressMsg) tea.Cmd {
	dialog := chatModel.reviewPage.submit
	keystroke := msg.String()
	if dialog.submitting {
		return nil
	}
	if chatModel.inserting {
		if keystroke == "esc" {
			chatModel.inserting = false
			return nil
		}
		var cmd tea.Cmd
		chatModel.commentInput, cmd = chatModel.commentInput.Update(msg)
		return cmd
	}
	choice := 0
	for index, option := range verdictLabels {
		if option.verdict == dialog.verdict {
			choice = index
		}
	}
	switch keystroke {
	case "esc", "q":
		chatModel.closeSubmit()
		return nil
	case "tab", "right", "l":
		dialog.verdict = verdictLabels[(choice+1)%len(verdictLabels)].verdict
		return nil
	case "shift+tab", "left", "h":
		dialog.verdict = verdictLabels[(choice+len(verdictLabels)-1)%len(verdictLabels)].verdict
		return nil
	case "1", "2", "3":
		dialog.verdict = verdictLabels[int(keystroke[0]-'1')].verdict
		return nil
	case "enter":
		return chatModel.submitReview()
	case ":":
		return chatModel.openCommandLine()
	}
	if _, insert := editNormal(&chatModel.commentInput, &chatModel.pendingKey, keystroke); insert {
		chatModel.inserting = true
	}
	return nil
}

// submitReview refuses an empty comment review here already, so it never
// reaches the forge.
func (chatModel *model) submitReview() tea.Cmd {
	page := &chatModel.reviewPage
	dialog := page.submit
	body := strings.TrimSpace(chatModel.commentInput.Value())
	if dialog.verdict == domain.VerdictComment && !page.draftsLoading && len(page.drafts)-page.staleDraftCount() == 0 && body == "" {
		chatModel.notice = "nothing to submit: write a summary or add drafts"
		return nil
	}
	dialog.submitting, dialog.err = true, nil
	ctx, review, verdict := chatModel.ctx, page.review, dialog.verdict
	return func() tea.Msg {
		count, err := review.Submit(ctx, verdict, body)
		return reviewSubmittedMsg{review: review, count: count, err: err}
	}
}

func (chatModel *model) reviewSubmitted(msg reviewSubmittedMsg) tea.Cmd {
	page := &chatModel.reviewPage
	if !page.open || page.review != msg.review {
		return nil
	}
	if msg.err != nil {
		if page.submit != nil {
			page.submit.submitting, page.submit.err = false, msg.err
		}
		mergeRequest, _ := page.mergeRequest()
		chatModel.notice = "submit failed: " + submitErrorText(msg.err, mergeRequest)
		return nil
	}
	chatModel.closeSubmit()
	chatModel.notice = fmt.Sprintf("review submitted with %d %s", msg.count, plural(msg.count, "comment", "comments"))
	if stale := page.staleDraftCount(); stale > 0 {
		chatModel.notice += fmt.Sprintf(" · %d stale %s kept: re-anchor with E+enter", stale, plural(stale, "draft", "drafts"))
	}
	page.threadsLoading, page.draftsLoading, page.generalLoading = true, true, true
	return tea.Batch(loadThreadsCmd(chatModel.ctx, page.review), loadDraftsCmd(chatModel.ctx, page.review), loadGeneralCommentsCmd(chatModel.ctx, page.review))
}

// submitErrorText names the forge by the host of the error, else of the
// merge request's API.
func submitErrorText(err error, mergeRequest domain.MergeRequest) string {
	host := "the forge"
	if apiBase, parseErr := url.Parse(mergeRequest.APIBase); parseErr == nil && apiBase.Host != "" {
		host = apiBase.Host
	}
	if hostError, isHostError := errors.AsType[*domain.ForgeHostError](err); isHostError {
		host = hostError.Host
	}
	switch {
	case errors.Is(err, domain.ErrForgeAuth):
		return "token for " + host + " rejected"
	case errors.Is(err, domain.ErrNoForgeToken):
		return "no token for " + host
	case errors.Is(err, context.DeadlineExceeded):
		return host + " did not answer"
	}
	return err.Error()
}

func (chatModel model) submitKeys() []string {
	switch dialog := chatModel.reviewPage.submit; {
	case dialog.submitting:
		return []string{"submitting…"}
	case chatModel.inserting:
		return []string{"esc normal", "enter newline"}
	}
	return []string{"tab verdict", "i summary", "enter submit", "esc cancel"}
}

// submitLines draws the dialog over sidebar and diff.
func (chatModel model) submitLines(width, height int) []string {
	page := chatModel.reviewPage
	dialog := page.submit
	mergeRequest, _ := page.mergeRequest()
	margin := strings.Repeat(" ", chatMargin)
	inner := max(width-2*chatMargin, 1)
	bold := lipgloss.NewStyle().Bold(true)
	lines := []string{
		margin + fitLine(bold.Render("Submit review · "+mergeRequestLabel(mergeRequest)+" "+mergeRequest.Title), inner),
		dimStyle.Render(strings.Repeat("─", width)),
	}
	const labelWidth = 10
	label := func(text string) string { return dimStyle.Render(fmt.Sprintf("%-*s", labelWidth, text)) }
	var options []string
	for index, option := range verdictLabels {
		text := fmt.Sprintf("%d %s", index+1, option.label)
		if option.verdict == dialog.verdict {
			options = append(options, selectedStyle.Render(" "+text+" "))
		} else {
			options = append(options, " "+text+" ")
		}
	}
	lines = append(lines, margin+label("Verdict")+strings.Join(options, ""))
	stale := page.staleDraftCount()
	count := len(page.drafts) - stale
	drafts := fmt.Sprintf(" %d %s to publish", count, plural(count, "comment", "comments"))
	if stale > 0 {
		drafts += errorStyle.Render(fmt.Sprintf(" · %d stale kept: re-anchor with E+enter", stale))
	}
	lines = append(lines, margin+label("Drafts")+drafts, margin+label("Summary"))
	box := inputBoxStyle.Width(max(inner, inputFrameWidth+1)).Render(chatModel.commentInput.View())
	for line := range strings.SplitSeq(box, "\n") {
		lines = append(lines, margin+line)
	}
	switch {
	case dialog.submitting:
		lines = append(lines, "", margin+statusBusyStyle.Render("submitting to "+mergeRequest.Forge+"…"))
	case dialog.err != nil:
		lines = append(lines, "")
		for _, line := range styledBlock("submit failed: "+submitErrorText(dialog.err, mergeRequest)+". The drafts are kept.", inner, errorStyle) {
			lines = append(lines, margin+line)
		}
	}
	return fitBlock(lines, width, height)
}

// staleLabel marks a draft written on an older head of the merge request,
// which S keeps back until it is saved again.
const staleLabel = "stale"

func (page reviewPage) draftStale(draft domain.ReviewDraft) bool {
	mergeRequest, known := page.mergeRequest()
	return known && draft.Stale(mergeRequest.HeadSHA)
}

func (page reviewPage) staleBadges(draft domain.ReviewDraft) []string {
	if !page.draftStale(draft) {
		return nil
	}
	return []string{errorStyle.Render(staleLabel)}
}

func (page reviewPage) staleDraftCount() int {
	count := 0
	for _, draft := range page.drafts {
		if page.draftStale(draft) {
			count++
		}
	}
	return count
}
