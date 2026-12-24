// FIXME(thaJeztah): remove once we are a module; the go:build directive prevents go from downgrading language version to go1.16:
//go:build go1.26

package container

import (
	"context"
	"os"
	gosignal "os/signal"
	"runtime"
	"time"

	"github.com/docker/cli/cli/command"
	"github.com/moby/moby/client"
	"github.com/moby/sys/signal"
	"github.com/sirupsen/logrus"
)

type (
	resizeFunc  func(context.Context, client.ConsoleSize) error
	getSizeFunc func() client.ConsoleSize
)

// consoleSizeFunc adapts a terminal size function to return a ConsoleSize.
func consoleSizeFunc(getSize func() (uint, uint)) getSizeFunc {
	return func() client.ConsoleSize {
		h, w := getSize()
		return client.ConsoleSize{Height: h, Width: w}
	}
}

func containerResizeFunc(apiClient client.ContainerAPIClient, id string) resizeFunc {
	return func(ctx context.Context, size client.ConsoleSize) error {
		_, err := apiClient.ContainerResize(ctx, id, client.ContainerResizeOptions{ //nolint:staticcheck// ignore S1016 to allow the options type to evolve independently.
			Height: size.Height,
			Width:  size.Width,
		})
		return err
	}
}

func execResizeFunc(apiClient client.ExecAPIClient, id string) resizeFunc {
	return func(ctx context.Context, size client.ConsoleSize) error {
		_, err := apiClient.ExecResize(ctx, id, client.ExecResizeOptions{ //nolint:staticcheck // ignore S1016 to allow the options type to evolve independently.
			Height: size.Height,
			Width:  size.Width,
		})
		return err
	}
}

// resizeTTY resizes the TTY to the given dimensions.
func resizeTTY(ctx context.Context, resize resizeFunc, size client.ConsoleSize) error {
	if size == (client.ConsoleSize{}) {
		return nil
	}
	if err := resize(ctx, size); err != nil {
		logrus.Debugf("Error resize: %s\r", err)
		return err
	}
	return nil
}

// retryTTYResize retries a failed initial resize up to ten times.
func retryTTYResize(ctx context.Context, resize func() error) {
	for retry := range 10 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(retry+1) * 10 * time.Millisecond):
			if err := resize(); err == nil || ctx.Err() != nil {
				return
			}
		}
	}
}

// MonitorTtySize updates the container tty size when the terminal tty changes size
//
// Deprecated: this function was only intended for internal use and will be removed in the next release.
func MonitorTtySize(ctx context.Context, cli command.Cli, id string, isExec bool) error {
	getSize := consoleSizeFunc(cli.Out().GetTtySize)
	if isExec {
		monitorTTYSize(ctx, getSize, execResizeFunc(cli.Client(), id))
	} else {
		monitorTTYSize(ctx, getSize, containerResizeFunc(cli.Client(), id))
	}
	return nil
}

// monitorTTYSize updates the TTY size when the terminal size changes.
// Monitoring stops when the context is canceled.
func monitorTTYSize(ctx context.Context, getSize getSizeFunc, resize resizeFunc) {
	if runtime.GOOS == "windows" {
		ticker := time.NewTicker(250 * time.Millisecond)
		monitorTTYSizeChanges(ctx, getSize, resize, ticker.C, ticker.Stop)
	} else {
		sigchan := make(chan os.Signal, 1)
		gosignal.Notify(sigchan, signal.SIGWINCH)
		monitorTTYSizeChanges(ctx, getSize, resize, sigchan, func() {
			gosignal.Stop(sigchan)
		})
	}
}

// monitorTTYSizeChanges performs the initial resize synchronously and
// monitors subsequent size changes asynchronously. Resize requests,
// including retries of the initial resize, are serialized.
//
// Resize requests are skipped if the terminal dimensions match those
// of the last successful resize.
func monitorTTYSizeChanges[T any](ctx context.Context, getSize getSizeFunc, resize resizeFunc, changes <-chan T, stop func()) {
	var previous client.ConsoleSize
	var initialized bool

	doResize := func() error {
		size := getSize()

		// Skip the resize if the dimensions match the last successful resize.
		if initialized && size == previous {
			return nil
		}
		if err := resizeTTY(ctx, resize, size); err != nil {
			return err
		}

		// Only record the dimensions on success so that a failed resize
		// can be retried even if the terminal size has not changed.
		previous = size
		initialized = true
		return nil
	}

	// Perform the initial resize synchronously before starting the monitor.
	err := doResize()
	go func() {
		defer stop()

		if err != nil && ctx.Err() == nil {
			retryTTYResize(ctx, doResize)
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-changes:
				if ctx.Err() != nil {
					return
				}
				_ = doResize()
			}
		}
	}()
}
