package localprocess

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// waitForExit drains the process like the agent session does and reports
// how it ended.
func waitForExit(t *testing.T, process port.Process, within time.Duration) error {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		_, _ = io.ReadAll(process.Stdout())
		_, _ = io.ReadAll(process.Stderr())
		result <- process.Wait()
	}()
	select {
	case err := <-result:
		return err
	case <-time.After(within):
		t.Fatal("process did not end")
	}
	return nil
}

var shortGraces = graces{input: 200 * time.Millisecond, interrupt: 200 * time.Millisecond, output: 200 * time.Millisecond}

func spawnReady(t *testing.T, ctx context.Context, script string, killArgv ...string) port.Process {
	t.Helper()
	process, err := Spawner{graces: &shortGraces}.Spawn(ctx, port.ProcessSpec{Dir: t.TempDir(), Argv: []string{"sh", "-c", script}, KillArgv: killArgv})
	if err != nil {
		t.Fatal(err)
	}
	ready := make([]byte, len("ready\n"))
	if _, err := io.ReadFull(process.Stdout(), ready); err != nil {
		t.Fatal(err)
	}
	return process
}

func TestCancelClosesInputBeforeInterrupting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	process := spawnReady(t, ctx, `trap '' INT; echo ready; cat >/dev/null; exit 7`)
	cancel()
	if exitError, ok := errors.AsType[*port.ExitError](waitForExit(t, process, 5*time.Second)); !ok || exitError.Code != 7 {
		t.Errorf("did not exit on its own after the input closed: %v", exitError)
	}
}

func TestCancelKillsAProcessIgnoringInputAndInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	process := spawnReady(t, ctx, `trap '' INT; echo ready; exec 0<&-; while :; do sleep 0.1; done`)
	cancel()
	if exitError, ok := errors.AsType[*port.ExitError](waitForExit(t, process, 5*time.Second)); !ok || exitError.Code != -1 {
		t.Errorf("not killed: %v", exitError)
	}
}

func TestKillRunsTheKillCommandAndEndsOutputHeldByAChild(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "killed")
	process := spawnReady(t, context.Background(), `echo ready; sleep 30 & while :; do sleep 0.1; done`, "touch", marker)
	if err := process.Kill(); err != nil {
		t.Fatal(err)
	}
	if exitError, ok := errors.AsType[*port.ExitError](waitForExit(t, process, 5*time.Second)); !ok || exitError.Code != -1 {
		t.Errorf("not killed: %v", exitError)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("kill command did not run: %v", err)
	}
}
