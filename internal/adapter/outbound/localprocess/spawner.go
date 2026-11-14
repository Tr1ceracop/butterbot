// Package localprocess implements port.ProcessSpawner with os/exec.
package localprocess

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const killCommandTimeout = 5 * time.Second

// graces of a cancelled process: it may exit on its closed input, then on
// the interrupt, before it is killed. output bounds how long a dead
// process's output stays open, as a child it left behind may hold the pipes.
type graces struct {
	input     time.Duration
	interrupt time.Duration
	output    time.Duration
}

var defaultGraces = graces{input: 2 * time.Second, interrupt: 5 * time.Second, output: 2 * time.Second}

// Spawner's zero value is ready to use.
type Spawner struct {
	// graces replaces defaultGraces when set, for the tests.
	graces *graces
}

var _ port.ProcessSpawner = Spawner{}

// Spawn stops a cancelled process by closing its input first: a wrapper
// such as `podman exec` passes the end of input on to what it runs, but
// neither forwards an interrupt nor survives a kill without orphaning it.
func (spawner Spawner) Spawn(ctx context.Context, spec port.ProcessSpec) (port.Process, error) {
	if len(spec.Argv) == 0 {
		return nil, errors.New("empty command")
	}
	command := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	command.Dir = spec.Dir
	command.Env = os.Environ()
	// Own pipes rather than exec's: Wait runs as soon as the process
	// starts, to notice its exit, and would close exec's pipes unread.
	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		closeAll(stdinReader, stdinWriter)
		return nil, err
	}
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		closeAll(stdinReader, stdinWriter, stdoutReader, stdoutWriter)
		return nil, err
	}
	command.Stdin, command.Stdout, command.Stderr = stdinReader, stdoutWriter, stderrWriter
	startErr := command.Start()
	closeAll(stdinReader, stdoutWriter, stderrWriter)
	if startErr != nil {
		closeAll(stdinWriter, stdoutReader, stderrReader)
		return nil, startErr
	}
	childGraces := defaultGraces
	if spawner.graces != nil {
		childGraces = *spawner.graces
	}
	child := &process{
		command:     command,
		graces:      childGraces,
		killArgv:    spec.KillArgv,
		dir:         spec.Dir,
		stdin:       stdinWriter,
		stdout:      &outputPipe{file: stdoutReader},
		stderr:      &outputPipe{file: stderrReader},
		exited:      make(chan struct{}),
		stopWatcher: make(chan struct{}),
	}
	go func() {
		child.exitErr = command.Wait()
		close(child.exited)
	}()
	go child.stopOnCancel(ctx)
	return child, nil
}

func closeAll(files ...*os.File) {
	for _, file := range files {
		_ = file.Close()
	}
}

type process struct {
	command  *exec.Cmd
	graces   graces
	killArgv []string
	dir      string
	stdin    *os.File
	stdout   *outputPipe
	stderr   *outputPipe

	exited  chan struct{}
	exitErr error
	// stopWatcher ends stopOnCancel once Wait has returned.
	stopWatcher chan struct{}
	waitOnce    sync.Once
	killOnce    sync.Once
	killErr     error
	outputOnce  sync.Once
}

func (child *process) Stdin() io.WriteCloser { return child.stdin }
func (child *process) Stdout() io.Reader     { return child.stdout }
func (child *process) Stderr() io.Reader     { return child.stderr }

func (child *process) Wait() error {
	<-child.exited
	child.waitOnce.Do(func() {
		close(child.stopWatcher)
		_ = child.stdin.Close()
		child.stdout.close()
		child.stderr.close()
	})
	if exitError, ok := errors.AsType[*exec.ExitError](child.exitErr); ok {
		return &port.ExitError{Code: exitError.ExitCode()}
	}
	return child.exitErr
}

// Kill runs the kill command first, so the agent behind a wrapper dies
// before the wrapper can no longer reach it.
func (child *process) Kill() error {
	child.killOnce.Do(func() {
		defer child.closeOutputAfterExit()
		select {
		case <-child.exited:
			return
		default:
		}
		var errs []error
		if len(child.killArgv) > 0 {
			errs = append(errs, child.runKillCommand())
		}
		if err := child.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			errs = append(errs, err)
		}
		child.killErr = errors.Join(errs...)
	})
	return child.killErr
}

func (child *process) runKillCommand() error {
	ctx, cancel := context.WithTimeout(context.Background(), killCommandTimeout)
	defer cancel()
	killCommand := exec.CommandContext(ctx, child.killArgv[0], child.killArgv[1:]...)
	killCommand.Dir = child.dir
	killCommand.Env = os.Environ()
	if output, err := killCommand.CombinedOutput(); err != nil {
		return errors.Join(err, errors.New(string(output)))
	}
	return nil
}

func (child *process) stopOnCancel(ctx context.Context) {
	select {
	case <-child.exited:
		return
	case <-child.stopWatcher:
		return
	case <-ctx.Done():
	}
	_ = child.stdin.Close()
	if child.exitsWithin(child.graces.input) {
		child.closeOutputAfterExit()
		return
	}
	_ = child.command.Process.Signal(os.Interrupt)
	if child.exitsWithin(child.graces.interrupt) {
		child.closeOutputAfterExit()
		return
	}
	_ = child.Kill()
}

func (child *process) exitsWithin(grace time.Duration) bool {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-child.exited:
		return true
	case <-timer.C:
		return false
	}
}

func (child *process) closeOutputAfterExit() {
	child.outputOnce.Do(func() {
		go func() {
			<-child.exited
			time.Sleep(child.graces.output)
			child.stdout.close()
			child.stderr.close()
		}()
	})
}

// outputPipe reads as ended once closed, so a reader cut off by close sees
// the end of output rather than an error.
type outputPipe struct {
	file   *os.File
	closed atomic.Bool
}

func (pipe *outputPipe) Read(buffer []byte) (int, error) {
	count, err := pipe.file.Read(buffer)
	if err != nil && pipe.closed.Load() {
		return count, io.EOF
	}
	return count, err
}

func (pipe *outputPipe) close() {
	pipe.closed.Store(true)
	_ = pipe.file.Close()
}
