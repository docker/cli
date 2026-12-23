package container

import (
	"context"
	"time"

	"github.com/docker/cli/cli/command"
)

// MonitorTtySize updates the container's TTY size when the terminal is resized.
func MonitorTtySize(ctx context.Context, cli command.Cli, id string, isExec bool) error {
	initTtySize(ctx, cli, id, isExec, resizeTty)
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()

		prevH, prevW := cli.Out().GetTtySize()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h, w := cli.Out().GetTtySize()
				if prevW != w || prevH != h {
					_ = resizeTty(ctx, cli, id, isExec)
				}
				prevH, prevW = h, w
			}
		}
	}()
	return nil
}
