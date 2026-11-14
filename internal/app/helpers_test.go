package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/adapter/outbound/fsstate"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func gitCommand(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(output)
}

// newRepo creates a repo on main at path with files committed.
func newRepo(t *testing.T, path string, files map[string]string) string {
	t.Helper()
	gitCommand(t, ".", "init", "-q", "-b", "main", path)
	writeFiles(t, path, files)
	gitCommand(t, path, "add", "--all")
	gitCommand(t, path, "commit", "-q", "--allow-empty", "-m", "init")
	return path
}

// resolvedTempDir resolves symlinks, as fsstate.Locate does, so paths compare equal.
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func isolateGitConfig(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

// setHostGitConfig stands in for the user's global config.
func setHostGitConfig(t *testing.T, keyValues ...string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(len(keyValues)/2))
	for index := 0; index < len(keyValues); index += 2 {
		t.Setenv("GIT_CONFIG_KEY_"+strconv.Itoa(index/2), keyValues[index])
		t.Setenv("GIT_CONFIG_VALUE_"+strconv.Itoa(index/2), keyValues[index+1])
	}
}

func layoutAt(t *testing.T, root string) fsstate.Layout {
	t.Helper()
	layout := fsstate.Layout{Root: root, StateDir: filepath.Join(root, fsstate.DirName)}
	if err := layout.Ensure(); err != nil {
		t.Fatal(err)
	}
	return layout
}

func diffSummary(files []domain.FileDiff) []string {
	var summary []string
	for _, file := range files {
		var lines []string
		for _, hunk := range file.Hunks {
			for _, line := range hunk.Lines {
				switch line.Kind {
				case domain.LineAdded:
					lines = append(lines, "+"+line.Text)
				case domain.LineRemoved:
					lines = append(lines, "-"+line.Text)
				}
			}
		}
		summary = append(summary, file.Path()+" "+strings.Join(lines, ","))
	}
	slices.Sort(summary)
	return summary
}
