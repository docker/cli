//go:build !windows

package container

import (
	"context"
	"os"
	"os/signal"

	"github.com/docker/cli/cli/command"
	"golang.org/x/sys/unix"
)

// MonitorTtySize updates the container's TTY size when the terminal is resized.
func MonitorTtySize(ctx context.Context, cli command.Cli, id string, isExec bool) error {
	// Queue SIGWINCH before reading the initial size so we don't miss a
	// resize while waiting for the daemon to apply it.
	sigchan := make(chan os.Signal, 1)
	signal.Notify(sigchan, unix.SIGWINCH)
	initTtySize(ctx, cli, id, isExec, resizeTty)
	go func() {
		defer signal.Stop(sigchan)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sigchan:
				_ = resizeTty(ctx, cli, id, isExec)
			}
		}
	}()
	return nil
}
