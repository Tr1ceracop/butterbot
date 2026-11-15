// Package gitexec runs the git CLI. go-git's worktree support is incomplete,
// and shelling out keeps behaviour identical to what the user sees by hand.
package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

func Run(ctx context.Context, dir string, args ...string) (string, error) {
	output, err := Output(ctx, dir, nil, args...)
	return strings.TrimSpace(output), err
}

// Output returns git's stdout untrimmed; env is added to git's environment.
func Output(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(output), nil
}

// Succeeds reports whether git exited 0, for commands whose answer is the exit code.
func Succeeds(ctx context.Context, dir string, args ...string) (bool, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	err := cmd.Run()
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return true, nil
}

// OutputAllowing is Output for commands that answer with an exit code
// too: an exit code in allowed is not an error and is returned.
func OutputAllowing(ctx context.Context, dir string, allowed []int, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && slices.Contains(allowed, exitErr.ExitCode()) {
		return string(output), exitErr.ExitCode(), nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(output), 0, nil
}
