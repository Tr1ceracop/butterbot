package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/git"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;]*m")

type snapshotFixture struct {
	renderer *git.DiffRenderer
	turn     domain.DiffRange
}

func newSnapshotFixture(t *testing.T) snapshotFixture {
	t.Helper()
	ctx := context.Background()
	root := resolvedTempDir(t)
	newRepo(t, root, map[string]string{"keep.txt": "1\n2\n3\n", "tail.txt": "a\nb"})
	layout := layoutAt(t, root)
	store := git.NewSnapshotStore(layout.SnapshotsDir(), layout.WorkspaceKey())
	repo := domain.WorkspaceRepo{Name: "svc", Path: root}
	before, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"keep.txt": "1\nzwei\n3\n", "tail.txt": "a\nc", "new.txt": "fresh\n"})
	after, err := store.Take(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	return snapshotFixture{
		renderer: git.NewDiffRenderer(layout.SnapshotsDir()),
		turn:     domain.DiffRange{Repo: "svc", From: before, To: after},
	}
}

func assertAligned(t *testing.T, rendered domain.RenderedDiff) {
	t.Helper()
	for index, row := range rendered.Rows {
		if row.Colored == "" && row.Plain != "" {
			t.Errorf("row %d has no coloured text: %q", index, row.Plain)
		}
		if row.Kind != domain.RowLine {
			continue
		}
		line := rendered.Files[row.File].Hunks[row.Hunk].Lines[row.Line]
		if row.Plain[1:] != line.Text {
			t.Errorf("row %d %q maps to line %q", index, row.Plain, line.Text)
		}
	}
}

func findRow(rendered domain.RenderedDiff, plain string) (domain.DiffRow, bool) {
	for _, row := range rendered.Rows {
		if row.Plain == plain {
			return row, true
		}
	}
	return domain.DiffRow{}, false
}

func TestDiffRendererGitColours(t *testing.T) {
	isolateGitConfig(t)
	fixture := newSnapshotFixture(t)
	rendered, err := fixture.renderer.RenderRange(context.Background(), fixture.turn)
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Coloring != domain.DiffColoredByGit || rendered.Fallback != "" {
		t.Fatalf("coloring %v, fallback %q", rendered.Coloring, rendered.Fallback)
	}
	if rendered.Snapshot != fixture.turn.To {
		t.Errorf("snapshot %q, want the range's new side %q", rendered.Snapshot, fixture.turn.To)
	}
	assertAligned(t, rendered)
	added, found := findRow(rendered, "+zwei")
	if !found {
		t.Fatalf("no +zwei row in %+v", rendered.Rows)
	}
	if !strings.Contains(added.Colored, "\x1b[") || ansiEscape.ReplaceAllString(added.Colored, "") != "+zwei" {
		t.Errorf("git colouring of +zwei: %q", added.Colored)
	}
	if line := rendered.Files[added.File].Hunks[added.Hunk].Lines[added.Line]; line.Kind != domain.LineAdded || line.NewNo != 2 {
		t.Errorf("+zwei maps to %+v", line)
	}
	noNewline := 0
	for _, row := range rendered.Rows {
		if row.Kind == domain.RowNoNewline {
			noNewline++
			if line := rendered.Files[row.File].Hunks[row.Hunk].Lines[row.Line]; !line.NoNewlineAtEnd {
				t.Errorf("no-newline row marks %+v", line)
			}
		}
	}
	if noNewline != 2 {
		t.Errorf("%d no-newline rows, want 2", noNewline)
	}

	onePath := fixture.turn
	onePath.Path = "new.txt"
	rendered, err = fixture.renderer.RenderRange(context.Background(), onePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(rendered.Files) != 1 || rendered.Files[0].Path() != "new.txt" {
		t.Errorf("path filter gave %+v", rendered.Files)
	}
}

func TestDiffRendererFilter(t *testing.T) {
	isolateGitConfig(t)
	fixture := newSnapshotFixture(t)
	cases := []struct {
		name         string
		filter       string
		wantColoring domain.DiffColoring
		wantFallback string
	}{
		{"keeps lines", "sed 's/^/FILTERED /'", domain.DiffColoredByFilter, ""},
		{"drops a line", "sed 1d", domain.DiffColoredByGit, "turned"},
		{"fails", "echo broken >&2; exit 3", domain.DiffColoredByGit, "broken"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			setHostGitConfig(t, "interactive.diffFilter", testCase.filter)
			rendered, err := fixture.renderer.RenderRange(context.Background(), fixture.turn)
			if err != nil {
				t.Fatal(err)
			}
			if rendered.Coloring != testCase.wantColoring {
				t.Errorf("coloring %v, want %v (fallback %q)", rendered.Coloring, testCase.wantColoring, rendered.Fallback)
			}
			if !strings.Contains(rendered.Fallback, testCase.wantFallback) || (testCase.wantFallback == "") != (rendered.Fallback == "") {
				t.Errorf("fallback %q, want it to mention %q", rendered.Fallback, testCase.wantFallback)
			}
			assertAligned(t, rendered)
			filtered := strings.HasPrefix(rendered.Rows[0].Colored, "FILTERED ")
			if filtered != (testCase.wantColoring == domain.DiffColoredByFilter) {
				t.Errorf("first row %q", rendered.Rows[0].Colored)
			}
		})
	}
}

func TestDiffRendererChange(t *testing.T) {
	isolateGitConfig(t)
	setHostGitConfig(t, "interactive.diffFilter", "sed 's/^/FILTERED /'")
	renderer := git.NewDiffRenderer(t.TempDir())
	rendered, err := renderer.RenderChange(context.Background(), domain.FileChange{
		Path: "/workspace/svc/../svc/cmd/main.go", Before: "a\nb\n", After: "a\nB\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Coloring != domain.DiffColoredByFilter {
		t.Errorf("coloring %v, fallback %q", rendered.Coloring, rendered.Fallback)
	}
	assertAligned(t, rendered)
	if len(rendered.Files) != 1 || rendered.Files[0].Path() != "workspace/svc/cmd/main.go" {
		t.Fatalf("files %+v", rendered.Files)
	}
	if rendered.Rows[0].Plain != "diff --git a/workspace/svc/cmd/main.go b/workspace/svc/cmd/main.go" {
		t.Errorf("header %q", rendered.Rows[0].Plain)
	}
	if _, found := findRow(rendered, "+B"); !found {
		t.Errorf("no +B row in %+v", rendered.Rows)
	}

	created, err := renderer.RenderChange(context.Background(), domain.FileChange{Path: "new.go", After: "x\n", Created: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Files) != 1 || created.Files[0].Status != domain.FileAdded || created.Files[0].Path() != "new.go" {
		t.Errorf("created file %+v", created.Files)
	}
}

func TestDiffRendererHostView(t *testing.T) {
	isolateGitConfig(t)
	fixture := newSnapshotFixture(t)
	ctx := context.Background()

	setHostGitConfig(t, "pager.diff", "less -R")
	if _, err := fixture.renderer.HostView(ctx, fixture.turn, true); !errors.Is(err, domain.ErrNoSideBySide) {
		t.Errorf("side-by-side with less: %v", err)
	}
	command, err := fixture.renderer.HostView(ctx, fixture.turn, false)
	if err != nil {
		t.Fatal(err)
	}
	process := exec.Command(command.Argv[0], command.Argv[1:]...)
	process.Dir = command.Dir
	process.Env = append(os.Environ(), command.Env...)
	output, err := process.Output()
	if err != nil {
		t.Fatalf("%v: %v", command.Argv, err)
	}
	if !strings.Contains(string(output), "+zwei") {
		t.Errorf("host view printed %q", output)
	}

	setHostGitConfig(t, "pager.diff", "/nix/store/x-delta/bin/delta --dark")
	command, err = fixture.renderer.HostView(ctx, fixture.turn, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(command.Argv, " "), "-c delta.paging=always -c delta.side-by-side=true diff") {
		t.Errorf("side-by-side argv %v", command.Argv)
	}
}
