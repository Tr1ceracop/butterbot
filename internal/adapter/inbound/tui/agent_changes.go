package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// commandsGroup heads the commands of a subagent's Changes: they may have
// changed files no diff of the agent's shows.
const commandsGroup = "commands · may have changed files"

// locationUnknown marks an edit whose place in the file was not found;
// its lines carry no numbers.
const locationUnknown = "location unknown"

// agentChangeCount tells when a subagent's Changes must be built again.
func (chatModel model) agentChangeCount(agentID string) int {
	count := 0
	for _, call := range chatModel.agentChangeCalls(agentID) {
		count++
		if call.finished != nil {
			count++
		}
	}
	return count
}

// agentChangeCalls are the subagent's own calls that may change files.
func (chatModel model) agentChangeCalls(agentID string) []*toolCall {
	call := chatModel.transcript.agentCall(agentID)
	if call == nil {
		return nil
	}
	var calls []*toolCall
	for _, subagentCall := range call.subagentCalls {
		if agentFilesChanged(subagentCall) {
			calls = append(calls, subagentCall)
		}
	}
	return calls
}

// agentDiffs lays a subagent's edits and writes out as the Changes tab's
// diffs, one per repo, each edit a file of its own; its commands follow.
// Subagents share the workspace, so these are what it asked for, located
// in the file where possible, not snapshots.
func (chatModel model) agentDiffs(agentID string) []domain.RenderedDiff {
	var diffs []domain.RenderedDiff
	diffOf := func(repo string) *domain.RenderedDiff {
		for index := range diffs {
			if len(diffs[index].Files) > 0 && diffs[index].Files[0].Repo == repo {
				return &diffs[index]
			}
		}
		diffs = append(diffs, domain.RenderedDiff{})
		return &diffs[len(diffs)-1]
	}
	var commands []*toolCall
	for _, call := range chatModel.agentChangeCalls(agentID) {
		if call.kind() == domain.ToolCommand {
			commands = append(commands, call)
			continue
		}
		if call.status() != callDone {
			continue
		}
		file, known := chatModel.agentFileDiff(call)
		if !known {
			continue
		}
		appendFile(diffOf(file.Repo), file, hunkRows)
	}
	if len(commands) > 0 {
		diff := domain.RenderedDiff{}
		for _, call := range commands {
			command := call.commandCall().Command
			file := domain.FileDiff{Repo: commandsGroup, NewPath: "$ " + firstLine(command)}
			appendFile(&diff, file, func(int, domain.FileDiff) []domain.DiffRow {
				var rows []domain.DiffRow
				for _, line := range strings.Split(strings.TrimSpace(command), "\n") {
					rows = append(rows, domain.DiffRow{Kind: domain.RowFileHeader, Hunk: -1, Line: -1, Plain: line})
				}
				return rows
			})
		}
		diffs = append(diffs, diff)
	}
	return diffs
}

func appendFile(diff *domain.RenderedDiff, file domain.FileDiff, rowsOf func(int, domain.FileDiff) []domain.DiffRow) {
	fileIndex := len(diff.Files)
	diff.Files = append(diff.Files, file)
	for _, row := range rowsOf(fileIndex, file) {
		row.File = fileIndex
		diff.Rows = append(diff.Rows, row)
	}
}

// agentFileDiff is an edit's file diff, under the repo that holds it.
func (chatModel model) agentFileDiff(call *toolCall) (domain.FileDiff, bool) {
	path := call.called.Action.Path
	if call.finished != nil && call.finished.Edit != nil {
		path = call.finished.Edit.Path
	}
	repo, relative := chatModel.repoOf(path)
	file := domain.FileDiff{Repo: repo, OldPath: relative, NewPath: relative}
	if edit := call.finished.Edit; edit != nil {
		file.Hunks = edit.Hunks
		if edit.Created {
			file.Status, file.OldPath = domain.FileAdded, ""
		}
		return file, true
	}
	change, known := inputChange(call.called.Action, "")
	if !known {
		return domain.FileDiff{}, false
	}
	hunk := domain.Hunk{Section: locationUnknown}
	if !change.Created {
		for _, text := range splitLines(change.Before) {
			hunk.Lines = append(hunk.Lines, domain.DiffLine{Kind: domain.LineRemoved, Text: text})
		}
	} else {
		file.Status, file.OldPath = domain.FileAdded, ""
	}
	for _, text := range splitLines(change.After) {
		hunk.Lines = append(hunk.Lines, domain.DiffLine{Kind: domain.LineAdded, Text: text})
	}
	hunk.OldLines, hunk.NewLines = len(splitLines(change.Before)), len(splitLines(change.After))
	file.Hunks = []domain.Hunk{hunk}
	return file, true
}

// repoOf splits an absolute path into the workspace repo holding it and the
// path within; outside the repos it is relative to the workspace root.
func (chatModel model) repoOf(path string) (string, string) {
	for _, repo := range chatModel.chat.Workspace().Repos {
		if relative, inside := strings.CutPrefix(path, strings.TrimSuffix(repo.Path, "/")+"/"); inside {
			return repo.Name, relative
		}
	}
	return filepath.Base(chatModel.transcript.rootDir), relativePath(path, chatModel.transcript.rootDir)
}

// hunkRows renders hunks like git's plain diff, coloured by line kind.
func hunkRows(_ int, file domain.FileDiff) []domain.DiffRow {
	var rows []domain.DiffRow
	for hunkIndex, hunk := range file.Hunks {
		header := fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
		if hunk.Section == locationUnknown {
			header = "@@ " + locationUnknown + " @@"
		}
		rows = append(rows, domain.DiffRow{Kind: domain.RowHunkHeader, Hunk: hunkIndex, Line: -1, Plain: header, Colored: toolStyle.Render(header)})
		for lineIndex, line := range hunk.Lines {
			marker, style := " ", dimStyle
			switch line.Kind {
			case domain.LineAdded:
				marker, style = "+", addedStyle
			case domain.LineRemoved:
				marker, style = "-", removedStyle
			}
			rows = append(rows, domain.DiffRow{Kind: domain.RowLine, Hunk: hunkIndex, Line: lineIndex, Plain: marker + line.Text, Colored: style.Render(marker + line.Text)})
		}
	}
	return rows
}
