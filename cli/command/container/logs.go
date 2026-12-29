package container

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"time"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/command/completion"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
	"github.com/spf13/cobra"
)

type logsOptions struct {
	follow     bool
	since      string
	until      string
	timestamps bool
	timezone   string
	details    bool
	tail       string

	container string
}

// newLogsCommand creates a new cobra.Command for "docker container logs"
func newLogsCommand(dockerCLI command.Cli) *cobra.Command {
	var opts logsOptions

	cmd := &cobra.Command{
		Use:   "logs [OPTIONS] CONTAINER",
		Short: "Fetch the logs of a container",
		Args:  cli.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.container = args[0]
			return runLogs(cmd.Context(), dockerCLI, &opts)
		},
		Annotations: map[string]string{
			"aliases": "docker container logs, docker logs",
		},
		ValidArgsFunction:     completion.ContainerNames(dockerCLI, true),
		DisableFlagsInUseLine: true,
	}

	flags := cmd.Flags()
	flags.BoolVarP(&opts.follow, "follow", "f", false, "Follow log output")
	flags.StringVar(&opts.since, "since", "", `Show logs since timestamp (e.g. "2013-01-02T13:23:37Z") or relative (e.g. "42m" for 42 minutes)`)
	flags.StringVar(&opts.until, "until", "", `Show logs before a timestamp (e.g. "2013-01-02T13:23:37Z") or relative (e.g. "42m" for 42 minutes)`)
	flags.SetAnnotation("until", "version", []string{"1.35"})
	flags.BoolVarP(&opts.timestamps, "timestamps", "t", false, "Show timestamps")
	flags.StringVar(&opts.timezone, "timezone", "", "Show timestamps in the specified time zone (e.g. Asia/Taipei or Local)")
	flags.BoolVar(&opts.details, "details", false, "Show extra details provided to logs")
	flags.StringVarP(&opts.tail, "tail", "n", "all", "Number of lines to show from the end of the logs")
	return cmd
}

func runLogs(ctx context.Context, dockerCli command.Cli, opts *logsOptions) error {
	var location *time.Location
	if opts.timezone != "" {
		var err error
		location, err = time.LoadLocation(opts.timezone)
		if err != nil {
			return fmt.Errorf("invalid value for --timezone: %w", err)
		}
	}

	c, err := dockerCli.Client().ContainerInspect(ctx, opts.container, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}

	resp, err := dockerCli.Client().ContainerLogs(ctx, c.Container.ID, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Since:      opts.since,
		Until:      opts.until,
		Timestamps: opts.timestamps || location != nil,
		Follow:     opts.follow,
		Tail:       opts.tail,
		Details:    opts.details,
	})
	if err != nil {
		return err
	}
	defer func() { _ = resp.Close() }()

	var stdout, stderr io.Writer = dockerCli.Out(), dockerCli.Err()
	if location != nil {
		out := &logTimestampWriter{dst: stdout, location: location}
		if c.Container.Config.Tty {
			return out.copyTTY(resp)
		}
		stdout = out
		stderr = &logTimestampWriter{dst: stderr, location: location}
	}
	if c.Container.Config.Tty {
		_, err = io.Copy(stdout, resp)
	} else {
		_, err = stdcopy.StdCopy(stdout, stderr, resp)
	}
	return err
}

// The daemon pads the fractional part of RFC3339 timestamps to nine digits.
const logTimestampFormat = "2006-01-02T15:04:05.000000000Z07:00"

type logTimestampWriter struct {
	dst      io.Writer
	location *time.Location
	buf      []byte
}

// StdCopy writes one frame per call. Convert just the timestamp at the
// beginning of the frame, leaving any log details and message bytes intact.
func (w *logTimestampWriter) Write(p []byte) (int, error) {
	stamp, rest, ok := bytes.Cut(p, []byte(" "))
	if !ok || len(stamp) > len(logTimestampFormat) {
		return w.dst.Write(p)
	}
	t, err := time.Parse(logTimestampFormat, string(stamp))
	if err != nil {
		return w.dst.Write(p)
	}
	w.buf = t.In(w.location).AppendFormat(w.buf[:0], logTimestampFormat)
	w.buf = append(w.buf, ' ')
	w.buf = append(w.buf, rest...)
	n, err := w.dst.Write(w.buf)
	if err != nil {
		return 0, err
	}
	if n != len(w.buf) {
		return 0, io.ErrShortWrite
	}
	// StdCopy expects the input length even if the new UTC offset is longer.
	return len(p), nil
}

// A TTY stream has no frame boundaries. Keep at most one incomplete timestamp
// across reads so --follow can display the payload without waiting for a newline.
func (w *logTimestampWriter) copyTTY(src io.Reader) error {
	buf := make([]byte, 32*1024)
	atStart := true
	pending := 0
	for {
		n, readErr := src.Read(buf[pending:])
		data := buf[:pending+n]
		pending = 0
		for len(data) > 0 {
			line, rest, newline := bytes.Cut(data, []byte{'\n'})
			if newline {
				line = data[:len(line)+1]
			} else if atStart && readErr == nil && len(line) <= len(logTimestampFormat) && bytes.IndexByte(line, ' ') < 0 {
				pending = copy(buf, line)
				break
			}

			dst := w.dst
			if atStart {
				dst = w
			}
			written, err := dst.Write(line)
			if err != nil {
				return err
			}
			if written != len(line) {
				return io.ErrShortWrite
			}
			atStart = newline
			data = rest
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
