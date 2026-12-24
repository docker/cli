package system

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

// TestEventsInterrupt verifies that interrupting the event stream
// preserves the signal-specific exit status without printing an error.
//
// Related to https://github.com/docker/cli/issues/7639
func TestEventsInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix signals")
	}

	since := time.Now().Format(time.RFC3339Nano)
	result := icmd.RunCommand("docker", "create", fixtures.BusyboxImage)
	result.Assert(t, icmd.Success)
	ctrID := strings.TrimSpace(result.Stdout())
	t.Cleanup(func() {
		icmd.RunCommand("docker", "rm", "-f", ctrID).Assert(t, icmd.Success)
	})

	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			cmd := exec.CommandContext(ctx, "docker", "events",
				"--since", since,
				"--filter", "container="+ctrID,
				"--filter", "event=create",
			)

			var stderr bytes.Buffer
			cmd.Stderr = &stderr

			stdout, err := cmd.StdoutPipe()
			assert.NilError(t, err)
			assert.NilError(t, cmd.Start())
			defer func() { _ = cmd.Process.Kill() }()

			scanner := bufio.NewScanner(stdout)
			assert.Assert(t, scanner.Scan(), "expected a container create event")
			assert.NilError(t, scanner.Err())

			assert.NilError(t, cmd.Process.Signal(sig))

			err = cmd.Wait()
			exitErr, ok := errors.AsType[*exec.ExitError](err)
			assert.Assert(t, ok)
			assert.Equal(t, exitErr.ExitCode(), 128+int(sig))
			assert.Equal(t, stderr.String(), "")
		})
	}
}
