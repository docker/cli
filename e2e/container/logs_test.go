package container

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/docker/cli/e2e/internal/fixtures"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/icmd"
)

// TestLogsFollowInterrupt verifies that interrupting a streaming API
// request preserves the signal-specific exit status, even if the API
// client returns a generic context cancellation error.
//
// Regression test for https://github.com/docker/cli/issues/7639
func TestLogsFollowInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires SIGINT")
	}

	result := icmd.RunCommand("docker", "run", "-d", fixtures.BusyboxImage, "sh", "-c", "echo ready; sleep 300")
	result.Assert(t, icmd.Success)
	ctrID := strings.TrimSpace(result.Stdout())
	t.Cleanup(func() {
		icmd.RunCommand("docker", "rm", "-f", ctrID).Assert(t, icmd.Success)
	})

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", "logs", "--follow", ctrID)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	assert.NilError(t, err)
	assert.NilError(t, cmd.Start())
	defer cmd.Process.Kill()

	scanner := bufio.NewScanner(stdout)
	assert.Assert(t, scanner.Scan(), "expected at least one log line from container")
	assert.NilError(t, scanner.Err())
	assert.NilError(t, cmd.Process.Signal(syscall.SIGINT))

	err = cmd.Wait()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	assert.Assert(t, ok)
	assert.Equal(t, exitErr.ExitCode(), 130)
	assert.Equal(t, stderr.String(), "")
}
