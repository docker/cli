//go:build !windows

package container

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/docker/cli/cli/streams"
	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/client"
	"golang.org/x/sys/unix"
	"gotest.tools/v3/assert"
)

func TestMonitorTtySizeDuringInitialResize(t *testing.T) {
	p, tty, err := pty.Open()
	assert.NilError(t, err)
	t.Cleanup(func() {
		tty.Close()
		p.Close()
	})
	assert.NilError(t, pty.Setsize(tty, &pty.Winsize{Rows: 24, Cols: 80}))

	// Wait for signal delivery before the initial resize returns. Otherwise a
	// late subscription could still receive the signal and mask the race.
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, unix.SIGWINCH)
	defer signal.Stop(winch)

	resized := make(chan client.ExecResizeOptions, 1)
	cli := test.NewFakeCli(&fakeClient{
		containerExecResizeFunc: func(_ string, opts client.ExecResizeOptions) (client.ExecResizeResult, error) {
			if opts.Width == 80 {
				assert.NilError(t, pty.Setsize(tty, &pty.Winsize{Rows: 30, Cols: 100}))
				assert.NilError(t, unix.Kill(os.Getpid(), unix.SIGWINCH))
				select {
				case <-winch:
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for SIGWINCH")
				}
			} else {
				select {
				case resized <- opts:
				default:
				}
			}
			return client.ExecResizeResult{}, nil
		},
	})
	cli.SetOut(streams.NewOut(tty))
	assert.NilError(t, MonitorTtySize(t.Context(), cli, "exec-id", true))
	select {
	case opts := <-resized:
		assert.Equal(t, opts, client.ExecResizeOptions{Height: 30, Width: 100})
	case <-time.After(5 * time.Second):
		t.Fatal("missed terminal resize during initialization")
	}
}

func TestIgnoredSignals(t *testing.T) {
	ignoredSignals := []syscall.Signal{unix.SIGPIPE, unix.SIGCHLD, unix.SIGURG}

	for _, s := range ignoredSignals {
		t.Run(unix.SignalName(s), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var called bool
			apiClient := &fakeClient{containerKillFunc: func(ctx context.Context, container string, options client.ContainerKillOptions) (client.ContainerKillResult, error) {
				called = true
				return client.ContainerKillResult{}, nil
			}}

			sigc := make(chan os.Signal)
			defer close(sigc)

			done := make(chan struct{})
			go func() {
				ForwardAllSignals(ctx, apiClient, t.Name(), sigc)
				close(done)
			}()

			timer := time.NewTimer(30 * time.Second)
			defer timer.Stop()

			select {
			case <-timer.C:
				t.Fatal("timeout waiting to send signal")
			case sigc <- s:
			case <-done:
			}

			// cancel the context so ForwardAllSignals will exit after it has processed the signal we sent.
			// This is how we know the signal was actually processed and are not introducing a flakey test.
			cancel()
			<-done

			assert.Assert(t, !called, "kill was called")
		})
	}
}
