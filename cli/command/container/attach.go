package container

import (
	"context"
	"errors"
	"io"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/command/completion"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/moby/sys/signal"
	"github.com/spf13/cobra"
)

// AttachOptions group options for `attach` command
type AttachOptions struct {
	NoStdin    bool
	Proxy      bool
	DetachKeys string
}

func inspectContainerAndCheckState(ctx context.Context, apiClient client.APIClient, args string) (*container.InspectResponse, error) {
	c, err := apiClient.ContainerInspect(ctx, args, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	if !c.Container.State.Running {
		return nil, errors.New("cannot attach to a stopped container, start it first")
	}
	if c.Container.State.Paused {
		return nil, errors.New("cannot attach to a paused container, unpause it first")
	}
	if c.Container.State.Restarting {
		return nil, errors.New("cannot attach to a restarting container, wait until it is running")
	}

	return &c.Container, nil
}

// newAttachCommand creates a new cobra.Command for `docker attach`
func newAttachCommand(dockerCLI command.Cli) *cobra.Command {
	var opts AttachOptions

	cmd := &cobra.Command{
		Use:   "attach [OPTIONS] CONTAINER",
		Short: "Attach local standard input, output, and error streams to a running container",
		Args:  cli.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			containerID := args[0]
			return RunAttach(cmd.Context(), dockerCLI, containerID, &opts)
		},
		Annotations: map[string]string{
			"aliases": "docker container attach, docker attach",
		},
		ValidArgsFunction: completion.ContainerNames(dockerCLI, false, func(ctr container.Summary) bool {
			return ctr.State != container.StatePaused
		}),
		DisableFlagsInUseLine: true,
	}

	flags := cmd.Flags()
	flags.BoolVar(&opts.NoStdin, "no-stdin", false, "Do not attach STDIN")
	flags.BoolVar(&opts.Proxy, "sig-proxy", true, "Proxy all received signals to the process")
	flags.StringVar(&opts.DetachKeys, "detach-keys", "", "Override the key sequence for detaching a container")
	return cmd
}

// RunAttach executes an `attach` command
//
//nolint:gocyclo
func RunAttach(ctx context.Context, dockerCLI command.Cli, containerID string, opts *AttachOptions) error {
	detachKeys := opts.DetachKeys
	if detachKeys == "" {
		detachKeys = dockerCLI.ConfigFile().DetachKeys
	}
	if err := validateDetachKeys(detachKeys); err != nil {
		return err
	}

	apiClient := dockerCLI.Client()

	// request channel to wait for client
	waitCtx := context.WithoutCancel(ctx)
	waitRes := apiClient.ContainerWait(waitCtx, containerID, client.ContainerWaitOptions{})

	c, err := inspectContainerAndCheckState(ctx, apiClient, containerID)
	if err != nil {
		return err
	}

	var in io.ReadCloser
	attachStdin := !opts.NoStdin && c.Config.OpenStdin
	if attachStdin {
		if c.Config.Tty && !dockerCLI.In().IsTerminal() {
			return errors.New("cannot attach stdin to a TTY-enabled container because stdin is not a terminal")
		}
		in = dockerCLI.In()
	}

	if opts.Proxy && !c.Config.Tty {
		sigc := notifyAllSignals()
		// since we're explicitly setting up signal handling here, and the daemon will
		// get notified independently of the clients ctx cancellation, we use this context
		// but without cancellation to avoid ForwardAllSignals from returning
		// before all signals are forwarded.
		bgCtx := context.WithoutCancel(ctx)
		go ForwardAllSignals(bgCtx, apiClient, containerID, sigc)
		defer signal.StopCatch(sigc)
	}

	res, err := apiClient.ContainerAttach(ctx, containerID, client.ContainerAttachOptions{
		Stream:     true,
		Stdin:      attachStdin,
		Stdout:     true,
		Stderr:     true,
		DetachKeys: detachKeys,
	})
	if err != nil {
		return err
	}
	defer res.HijackedResponse.Close()

	// If use docker attach command to attach to a stop container, it will return
	// "You cannot attach to a stopped container" error, it's ok, but when
	// attach to a running container, it(docker attach) use inspect to check
	// the container's state, if it pass the state check on the client side,
	// and then the container is stopped, docker attach command still attach to
	// the container and not exit.
	//
	// Recheck the container's state to avoid attach block.
	_, err = inspectContainerAndCheckState(ctx, apiClient, containerID)
	if err != nil {
		return err
	}

	if c.Config.Tty && dockerCLI.Out().IsTerminal() {
		resizeCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		resizeTTYOnAttach(resizeCtx, dockerCLI, containerID)
	}

	result := handleStream(ctx, streamOptions{
		streams:      dockerCLI,
		inputStream:  in,
		outputStream: dockerCLI.Out(),
		errorStream:  dockerCLI.Err(),
		resp:         res.HijackedResponse,
		tty:          c.Config.Tty,
		detachKeys:   detachKeys,
	})
	// if the context was canceled, this was likely intentional and we shouldn't return an error
	if result.err != nil && !errors.Is(result.err, context.Canceled) {
		return result.err
	}
	if result.detached {
		// The user detached. Don't wait for the container to exit.
		return nil
	}

	return getExitStatus(waitRes)
}

func getExitStatus(waitRes client.ContainerWaitResult) error {
	select {
	case result := <-waitRes.Result:
		if result.Error != nil {
			return errors.New(result.Error.Message)
		}
		if result.StatusCode != 0 {
			return cli.StatusError{StatusCode: int(result.StatusCode)}
		}
	case err := <-waitRes.Error:
		return err
	}

	return nil
}

func resizeTTYOnAttach(ctx context.Context, dockerCLI command.Cli, containerID string) {
	resize := containerResizeFunc(dockerCLI.Client(), containerID)
	getSize := consoleSizeFunc(dockerCLI.Out().GetTtySize)

	// Force a redraw of the shell prompt when reattaching without
	// changing the terminal size. Otherwise, the user may need to
	// manually resize the terminal or press enter.
	//
	// See https://github.com/moby/moby/issues/8521
	size := getSize()
	size.Height++
	size.Width++
	_ = resizeTTY(ctx, resize, size)

	// Restore the actual terminal size and monitor subsequent changes.
	monitorTTYSize(ctx, getSize, resize)
}
