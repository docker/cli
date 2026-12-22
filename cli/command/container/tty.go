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

// initTTYSize resizes the TTY to match the terminal size. If the initial
// resize fails, it retries asynchronously up to ten times.
func initTTYSize(ctx context.Context, getSize getSizeFunc, resize resizeFunc) {
	if err := resizeTTY(ctx, resize, getSize()); err != nil {
		go func() {
			for retry := range 10 {
				time.Sleep(time.Duration(retry+1) * 10 * time.Millisecond)
				if err := resizeTTY(ctx, resize, getSize()); err == nil {
					return
				}
			}
		}()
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
func monitorTTYSize(ctx context.Context, getSize getSizeFunc, resize resizeFunc) {
	initTTYSize(ctx, getSize, resize)
	if runtime.GOOS == "windows" {
		go func() {
			previous := getSize()
			for {
				time.Sleep(250 * time.Millisecond)
				size := getSize()

				if size != previous {
					_ = resizeTTY(ctx, resize, size)
				}
				previous = size
			}
		}()
	} else {
		sigchan := make(chan os.Signal, 1)
		gosignal.Notify(sigchan, signal.SIGWINCH)
		go func() {
			for range sigchan {
				_ = resizeTTY(ctx, resize, getSize())
			}
		}()
	}
}
