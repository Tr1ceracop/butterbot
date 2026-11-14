package localprocess

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func TestSpawnRunsInDirWithTheParentEnvironment(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUTTERBOT_SPAWN_TEST", "inherited")
	process, err := Spawner{}.Spawn(context.Background(), port.ProcessSpec{
		Dir:  dir,
		Argv: []string{"sh", "-c", `read line; echo "$line $(pwd) $BUTTERBOT_SPAWN_TEST"; echo oops >&2; exit 3`},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(process.Stdin(), "hello\n"); err != nil {
		t.Fatal(err)
	}
	stdout, _ := io.ReadAll(process.Stdout())
	stderr, _ := io.ReadAll(process.Stderr())
	if got, want := strings.TrimSpace(string(stdout)), "hello "+dir+" inherited"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
	if strings.TrimSpace(string(stderr)) != "oops" {
		t.Errorf("stderr %q", stderr)
	}
	if exitError, ok := errors.AsType[*port.ExitError](process.Wait()); !ok || exitError.Code != 3 {
		t.Errorf("wait: %v", exitError)
	}
}

func TestSpawnFailsForAMissingCommand(t *testing.T) {
	if _, err := (Spawner{}).Spawn(context.Background(), port.ProcessSpec{Dir: os.TempDir(), Argv: []string{"butterbot-no-such-command"}}); err == nil {
		t.Error("no error")
	}
}
