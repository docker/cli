package container

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"

	"github.com/docker/cli/cli/command"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
	"github.com/moby/term"
	"github.com/sirupsen/logrus"
)

// The default escape key sequence: ctrl-p, ctrl-q
// TODO: This could be moved to `pkg/term`.
var defaultEscapeKeys = []byte{16, 17}

// readCloserWrapper wraps an io.Reader, and implements an io.ReadCloser
// It calls the given callback function when closed.
type readCloserWrapper struct {
	io.Reader
	closer func() error
}

// Close calls back the passed closer function
func (r *readCloserWrapper) Close() error {
	return r.closer()
}

func validateDetachKeys(keys string) error {
	if keys == "" {
		return nil
	}
	if _, err := term.ToBytes(keys); err != nil {
		return invalidParameter(fmt.Errorf("invalid detach keys (%s): %w", keys, err))
	}
	return nil
}

// streamOptions configures streaming input and output over a hijacked connection.
type streamOptions struct {
	streams      command.Streams
	inputStream  io.ReadCloser
	outputStream io.Writer
	errorStream  io.Writer

	resp client.HijackedResponse

	tty        bool
	detachKeys string
}

type streamResult struct {
	detached bool
	err      error
}

// handleStreamAsync starts streaming in a separate goroutine and returns a
// channel that receives the result. The channel is buffered so the
// goroutine can exit even if the caller stops waiting for the result.
func handleStreamAsync(ctx context.Context, h streamOptions) <-chan streamResult {
	resultCh := make(chan streamResult, 1)
	go func() {
		resultCh <- handleStream(ctx, h)
	}()
	return resultCh
}

// handleStream sets up IO and streams stdin/stdout to/from the hijacked
// connection until output completes, the user enters the detach key
// sequence in TTY mode, or the given context is canceled.
//
// The result indicates whether the user detached or an error occurred.
// A zero-value result indicates normal completion.
func handleStream(ctx context.Context, opts streamOptions) streamResult {
	restoreInput, err := setupInput(&opts)
	if err != nil {
		return streamResult{err: fmt.Errorf("unable to setup input stream: %s", err)}
	}

	defer restoreInput()

	outputDone := beginOutputStream(&opts, restoreInput)
	inputDone, detached := beginInputStream(&opts, restoreInput)

	select {
	case err := <-outputDone:
		return streamResult{err: err}
	case <-inputDone:
		// Input stream has closed.
		if opts.outputStream != nil || opts.errorStream != nil {
			// Wait for output to complete streaming.
			select {
			case err := <-outputDone:
				return streamResult{err: err}
			case <-ctx.Done():
				return streamResult{err: ctx.Err()}
			}
		}
		return streamResult{}
	case <-detached:
		// Got a detach key sequence.
		return streamResult{detached: true}
	case <-ctx.Done():
		return streamResult{err: ctx.Err()}
	}
}

func setupInput(h *streamOptions) (restore func(), _ error) {
	if h.inputStream == nil || !h.tty {
		// No need to setup input TTY.
		// The restore func is a nop.
		return func() {}, nil
	}
	if err := validateDetachKeys(h.detachKeys); err != nil {
		return nil, err
	}
	if err := setRawTerminal(h.streams); err != nil {
		return nil, fmt.Errorf("unable to set IO streams as raw terminal: %s", err)
	}

	// Use sync.Once so we may call restore multiple times but ensure we
	// only restore the terminal once.
	restore = sync.OnceFunc(func() {
		_ = restoreTerminal(h.streams, h.inputStream)
	})

	// Wrap the input to detect detach escape sequence.
	// Use default escape keys if an invalid sequence is given.
	escapeKeys := defaultEscapeKeys
	if h.detachKeys != "" {
		var err error
		escapeKeys, err = term.ToBytes(h.detachKeys)
		if err != nil {
			restore()
			return nil, err
		}
	}

	h.inputStream = &readCloserWrapper{
		Reader: term.NewEscapeProxy(h.inputStream, escapeKeys),
		closer: h.inputStream.Close,
	}

	return restore, nil
}

func beginOutputStream(h *streamOptions, restoreInput func()) <-chan error {
	if h.outputStream == nil && h.errorStream == nil {
		// There is no need to copy output.
		return nil
	}

	// Buffer the result so the goroutine can exit even if stream returns early.
	outputDone := make(chan error, 1)
	go func() {
		var err error

		// When TTY is ON, use regular copy
		if h.outputStream != nil && h.tty {
			_, err = io.Copy(h.outputStream, h.resp.Reader)
			// We should restore the terminal as soon as possible
			// once the connection ends so any following print
			// messages will be in normal type.
			restoreInput()
		} else {
			_, err = stdcopy.StdCopy(h.outputStream, h.errorStream, h.resp.Reader)
		}

		logrus.Debug("[hijack] End of stdout")

		if err != nil {
			logrus.Debugf("Error receiveStdout: %s", err)
		}

		outputDone <- err
	}()

	return outputDone
}

func beginInputStream(opts *streamOptions, restoreInput func()) (doneC, detachedC <-chan struct{}) {
	inputDone := make(chan struct{})
	detached := make(chan struct{})

	go func() {
		if opts.inputStream != nil {
			_, err := io.Copy(opts.resp.Conn, opts.inputStream)
			// We should restore the terminal as soon as possible
			// once the connection ends so any following print
			// messages will be in normal type.
			restoreInput()

			logrus.Debug("[hijack] End of stdin")

			// TCPConn.ReadFrom wraps the escape error in a net.OpError.
			var escapeErr term.EscapeError
			if errors.As(err, &escapeErr) {
				close(detached)
				return
			}

			if err != nil {
				// This error will also occur on the receive
				// side (from stdout) where it will be
				// propagated back to the caller.
				logrus.Debugf("Error sendStdin: %s", err)
			}
		}

		if err := opts.resp.CloseWrite(); err != nil {
			logrus.Debugf("Couldn't send EOF: %s", err)
		}

		close(inputDone)
	}()

	return inputDone, detached
}

func setRawTerminal(streams command.Streams) error {
	if err := streams.In().SetRawTerminal(); err != nil {
		return err
	}
	return streams.Out().SetRawTerminal()
}

func restoreTerminal(streams command.Streams, in io.Closer) error {
	streams.In().RestoreTerminal()
	streams.Out().RestoreTerminal()
	// WARNING: DO NOT REMOVE THE OS CHECKS !!!
	// For some reason this Close call blocks on darwin..
	// As the client exits right after, simply discard the close
	// until we find a better solution.
	//
	// This can also cause the client on Windows to get stuck in Win32 CloseHandle()
	// in some cases. See https://github.com/docker/docker/issues/28267#issuecomment-288237442
	// Tracked internally at Microsoft by VSO #11352156. In the
	// Windows case, you hit this if you are using the native/v2 console,
	// not the "legacy" console, and you start the client in a new window. eg
	// `start docker run --rm -it microsoft/nanoserver cmd /s /c echo foobar`
	// will hang. Remove start, and it won't repro.
	if in != nil && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return in.Close()
	}
	return nil
}
