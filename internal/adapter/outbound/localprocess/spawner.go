// Package localprocess implements port.ProcessSpawner with os/exec.
package localprocess

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// exitGrace is how long a cancelled process may take to exit after the
// interrupt before it is killed.
const exitGrace = 10 * time.Second

type Spawner struct{}

var _ port.ProcessSpawner = Spawner{}

// Spawn interrupts rather than kills on cancel: a wrapper such as
// `podman exec` forwards the interrupt, a kill would orphan what it runs.
func (Spawner) Spawn(ctx context.Context, spec port.ProcessSpec) (port.Process, error) {
	if len(spec.Argv) == 0 {
		return nil, errors.New("empty command")
	}
	command := exec.CommandContext(ctx, spec.Argv[0], spec.Argv[1:]...)
	command.Dir = spec.Dir
	command.Env = os.Environ()
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = exitGrace
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	return &process{command: command, stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

type process struct {
	command *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.Reader
	stderr  io.Reader
}

func (child *process) Stdin() io.WriteCloser { return child.stdin }
func (child *process) Stdout() io.Reader     { return child.stdout }
func (child *process) Stderr() io.Reader     { return child.stderr }

func (child *process) Wait() error {
	err := child.command.Wait()
	if exitError, ok := errors.AsType[*exec.ExitError](err); ok {
		return &port.ExitError{Code: exitError.ExitCode()}
	}
	return err
}
