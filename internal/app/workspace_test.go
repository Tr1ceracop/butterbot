package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/git"
)

func mkdirs(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func locate(t *testing.T, options fsstate.LayoutOptions) fsstate.Layout {
	t.Helper()
	layout, err := fsstate.Locate(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func TestLocateSearchesUpForTheStateDir(t *testing.T) {
	isolateGitConfig(t)
	home := resolvedTempDir(t)
	root := filepath.Join(home, "work")
	deep := filepath.Join(root, "a", "b")
	mkdirs(t, deep, filepath.Join(root, fsstate.DirName))
	layout := locate(t, fsstate.LayoutOptions{WorkingDir: deep, Home: home})
	if layout.Root != root || layout.StateDir != filepath.Join(root, fsstate.DirName) {
		t.Errorf("layout %+v, want root %s", layout, root)
	}
}

func TestLocateStopsAtHome(t *testing.T) {
	isolateGitConfig(t)
	outside := resolvedTempDir(t)
	home := filepath.Join(outside, "home")
	start := filepath.Join(home, "scratch")
	mkdirs(t, start, filepath.Join(outside, fsstate.DirName), filepath.Join(home, fsstate.DirName))
	if layout := locate(t, fsstate.LayoutOptions{WorkingDir: start, Home: home}); layout.Root != start {
		t.Errorf("root %s, want the working dir %s: neither $HOME nor above it is searched", layout.Root, start)
	}
	if layout := locate(t, fsstate.LayoutOptions{WorkingDir: home, Home: home}); layout.Root != home {
		t.Errorf("root %s, want $HOME itself when starting there", layout.Root)
	}
}

func TestLocateFallsBackToTheGitTopLevel(t *testing.T) {
	isolateGitConfig(t)
	home := resolvedTempDir(t)
	repo := newRepo(t, filepath.Join(home, "repo"), map[string]string{"sub/x.txt": "x\n"})
	if layout := locate(t, fsstate.LayoutOptions{WorkingDir: filepath.Join(repo, "sub"), Home: home}); layout.Root != repo {
		t.Errorf("root %s, want the top level %s", layout.Root, repo)
	}
}

func TestLocateFindsAMultiRepoWorkspaceFromItsRepos(t *testing.T) {
	isolateGitConfig(t)
	home := resolvedTempDir(t)
	parent := filepath.Join(home, "project")
	api := newRepo(t, filepath.Join(parent, "api"), map[string]string{"x.txt": "x\n"})
	newRepo(t, filepath.Join(parent, "web"), nil)

	first := locate(t, fsstate.LayoutOptions{WorkingDir: parent, Home: home})
	if first.Root != parent {
		t.Fatalf("first run: root %s, want %s", first.Root, parent)
	}
	if err := first.Ensure(); err != nil {
		t.Fatal(err)
	}
	if later := locate(t, fsstate.LayoutOptions{WorkingDir: api, Home: home}); later.Root != parent {
		t.Errorf("later run from a repo: root %s, want %s", later.Root, parent)
	}
	workspace, err := git.NewWorkspaceSource(parent).Workspace(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, repo := range workspace.Repos {
		names = append(names, repo.Name)
	}
	if len(names) != 2 || names[0] != "api" || names[1] != "web" {
		t.Errorf("repos %v", names)
	}
}

func TestLocateHonoursDirAndState(t *testing.T) {
	isolateGitConfig(t)
	home := resolvedTempDir(t)
	dir := filepath.Join(home, "elsewhere")
	mkdirs(t, dir, filepath.Join(home, fsstate.DirName))
	t.Chdir(home)
	layout := locate(t, fsstate.LayoutOptions{WorkingDir: home, Home: home, Dir: "elsewhere", StateDir: "state/nested"})
	if layout.Root != dir || layout.StateDir != filepath.Join(home, "state", "nested") || layout.AgentDir != dir {
		t.Errorf("layout %+v", layout)
	}
	if _, err := fsstate.Locate(context.Background(), fsstate.LayoutOptions{WorkingDir: home, Dir: filepath.Join(home, "missing")}); err == nil {
		t.Error("a missing --dir is no error")
	}
}

func TestLocateRunsTheAgentInTheNearestRepoInsideTheRoot(t *testing.T) {
	isolateGitConfig(t)
	home := resolvedTempDir(t)
	outer := newRepo(t, filepath.Join(home, "outer"), nil)
	root := filepath.Join(outer, "workspace")
	api := newRepo(t, filepath.Join(root, "api"), map[string]string{"internal/x.txt": "x\n"})
	plain := filepath.Join(root, "notes", "deep")
	mkdirs(t, plain, filepath.Join(root, fsstate.DirName))

	cases := []struct {
		name       string
		workingDir string
		want       string
	}{
		{"root", root, root},
		{"repo top level", api, api},
		{"inside a repo", filepath.Join(api, "internal"), api},
		{"git top level above the root", plain, plain},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			layout := locate(t, fsstate.LayoutOptions{WorkingDir: testCase.workingDir, Home: home})
			if layout.Root != root || layout.AgentDir != testCase.want {
				t.Errorf("root %s, agent dir %s; want root %s, agent dir %s", layout.Root, layout.AgentDir, root, testCase.want)
			}
		})
	}
}

func TestLocateRunsTheAgentInTheWorkingDirWithoutGit(t *testing.T) {
	isolateGitConfig(t)
	home := resolvedTempDir(t)
	root := filepath.Join(home, "work")
	deep := filepath.Join(root, "a", "b")
	mkdirs(t, deep, filepath.Join(root, fsstate.DirName))
	if layout := locate(t, fsstate.LayoutOptions{WorkingDir: deep, Home: home}); layout.AgentDir != deep {
		t.Errorf("agent dir %s, want the working dir %s", layout.AgentDir, deep)
	}
}

func TestEnsureIgnoresTheStateDir(t *testing.T) {
	isolateGitConfig(t)
	repo := newRepo(t, filepath.Join(resolvedTempDir(t), "repo"), nil)
	layout := layoutAt(t, repo)
	content, err := os.ReadFile(filepath.Join(layout.StateDir, ".gitignore"))
	if err != nil || string(content) != "*\n" {
		t.Errorf(".gitignore %q, %v", content, err)
	}
	mkdirs(t, layout.SessionsDir())
	writeFiles(t, layout.SessionsDir(), map[string]string{"s.jsonl": "{}\n"})
	if status := gitOutput(t, repo, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("git status shows the state dir:\n%s", status)
	}
}
