package container

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/docker/cli/v29/e2e/internal/fixtures"
	"github.com/moby/term"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/icmd"
	"gotest.tools/v3/poll"
	"gotest.tools/v3/skip"
)

func TestAttachExitCode(t *testing.T) {
	const exitCode = 21
	result := icmd.RunCommand("docker", "run", "-d", "-i", "--rm", fixtures.AlpineImage, "sh", "-c", fmt.Sprintf("read; exit %d", exitCode))
	result.Assert(t, icmd.Success)

	containerID := strings.TrimSpace(result.Stdout())

	result = icmd.RunCmd(icmd.Command("docker", "attach", containerID), withStdinNewline)
	result.Assert(t, icmd.Expected{ExitCode: exitCode})
}

func withStdinNewline(cmd *icmd.Cmd) {
	cmd.Stdin = strings.NewReader("\n")
}

// Regression test for https://github.com/docker/cli/issues/7607
func TestAttachDetach(t *testing.T) {
	result := icmd.RunCommand("docker", "run", "--rm", "-dit", fixtures.AlpineImage, "sleep", "30")
	result.Assert(t, icmd.Success)
	containerID := strings.TrimSpace(result.Stdout())
	defer icmd.RunCommand("docker", "rm", "-f", containerID)

	p, tty, err := pty.Open()
	assert.NilError(t, err)
	defer p.Close()
	defer tty.Close()
	initial, err := term.SaveState(tty.Fd())
	assert.NilError(t, err)

	attach := icmd.StartCmd(icmd.Command("docker", "attach", containerID), icmd.WithStdin(tty))
	assert.NilError(t, attach.Error)
	// Wait for raw mode so the terminal doesn't consume Ctrl+Q as flow control.
	poll.WaitOn(t, func(poll.LogT) poll.Result {
		state, err := term.SaveState(tty.Fd())
		if err != nil {
			return poll.Error(err)
		}
		if *state == *initial {
			return poll.Continue("waiting for docker attach to enter raw mode")
		}
		return poll.Success()
	})
	_, err = p.Write([]byte{16, 17}) // Ctrl+P, Ctrl+Q
	assert.NilError(t, err)
	icmd.WaitOnCmd(10*time.Second, attach).Assert(t, icmd.Expected{Err: icmd.None})

	restored, err := term.SaveState(tty.Fd())
	assert.NilError(t, err)
	assert.Equal(t, *restored, *initial)
	icmd.RunCommand("docker", "inspect", "-f", "{{.State.Running}}", containerID).Assert(t, icmd.Expected{Out: "true"})
}

// Regression test for https://github.com/docker/cli/issues/5294
func TestAttachInterrupt(t *testing.T) {
	// this is a new test, it already did not work (inside dind) when over ssh
	// todo(laurazard): make this test work w/ dind over ssh
	skip.If(t, strings.Contains(os.Getenv("DOCKER_HOST"), "ssh://"))

	result := icmd.RunCommand("docker", "run", "-d", fixtures.AlpineImage,
		"sh", "-c", "trap \"exit 33\" SIGINT; for i in $(seq 100); do sleep 0.1; done; exit 34")
	result.Assert(t, icmd.Success)
	containerID := strings.TrimSpace(result.Stdout())

	// run it as such so we can signal it later
	c := exec.Command("docker", "attach", containerID)
	d := bytes.Buffer{}
	c.Stdout = &d
	c.Stderr = &d
	_, err := pty.Start(c)
	assert.NilError(t, err)

	// have to wait a bit to give time for the command to execute/print
	time.Sleep(500 * time.Millisecond)
	c.Process.Signal(os.Interrupt)

	_ = c.Wait()
	// the CLI should exit with 33 (the SIGINT was forwarded to the container), and the
	// CLI process waited for the container exit and properly captured/set the exit code
	assert.Equal(t, c.ProcessState.ExitCode(), 33)
}
