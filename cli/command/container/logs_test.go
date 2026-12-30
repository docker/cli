package container

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestRunLogs(t *testing.T) {
	inspectFn := func(containerID string) (client.ContainerInspectResult, error) {
		return client.ContainerInspectResult{
			Container: container.InspectResponse{
				Config: &container.Config{Tty: true},
				State:  &container.State{Running: false},
			},
		}, nil
	}

	testcases := []struct {
		doc           string
		options       *logsOptions
		client        *fakeClient
		expectedError string
		expectedOut   string
		expectedErr   string
	}{
		{
			doc:         "successful logs",
			expectedOut: "foo",
			options:     &logsOptions{},
			client: &fakeClient{
				logFunc: func(container string, opts client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
					assert.Assert(t, !opts.Timestamps)
					return mockContainerLogsResult("foo"), nil
				},
				inspectFunc: inspectFn,
			},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.doc, func(t *testing.T) {
			cli := test.NewFakeCli(testcase.client)

			err := runLogs(context.TODO(), cli, testcase.options)
			if testcase.expectedError != "" {
				assert.ErrorContains(t, err, testcase.expectedError)
			} else if !assert.Check(t, err) {
				return
			}
			assert.Check(t, is.Equal(testcase.expectedOut, cli.OutBuffer().String()))
			assert.Check(t, is.Equal(testcase.expectedErr, cli.ErrBuffer().String()))
		})
	}
}

func TestLogsTimezone(t *testing.T) {
	const (
		stamp = "2026-12-31T20:30:00.012300000Z"
		local = "2027-01-01T04:30:00.012300000+08:00"
	)
	frame := func(stream byte, line string) string {
		header := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(header[4:], uint32(len(line)))
		return string(header) + line
	}

	for _, tc := range []struct {
		name   string
		args   []string
		tty    bool
		input  string
		stdout string
		stderr string
	}{
		{
			name:   "timestamps alone preserve the original time zone",
			args:   []string{"-t"},
			tty:    true,
			input:  stamp + " output\n",
			stdout: stamp + " output\n",
		},
		{
			name:   "a timezone requests timestamps and keeps streams separate",
			args:   []string{"--timezone=Asia/Taipei", "--details"},
			input:  frame(1, stamp+" key=value text "+stamp+"\n") + frame(2, stamp+" key=value error\n"),
			stdout: local + " key=value text " + stamp + "\n",
			stderr: local + " key=value error\n",
		},
		{
			name:   "each frame has its own timestamp even without newlines",
			args:   []string{"-t", "--timezone=Asia/Taipei"},
			input:  frame(1, stamp+" first") + frame(1, stamp+" second"),
			stdout: local + " first" + local + " second",
		},
		{
			name:   "tty uses the offset in effect at the time of each entry",
			tty:    true,
			args:   []string{"-t", "--timezone=America/New_York", "--follow"},
			input:  "2024-11-03T05:30:00.000000000Z first\r\n2024-11-03T07:30:00.000000000+01:00 second",
			stdout: "2024-11-03T01:30:00.000000000-04:00 first\r\n2024-11-03T01:30:00.000000000-05:00 second",
		},
		{
			name:   "tty converts only the line prefix",
			tty:    true,
			args:   []string{"--timezone=Asia/Taipei"},
			input:  stamp + " original event at " + stamp + " UTC\n",
			stdout: local + " original event at " + stamp + " UTC\n",
		},
		{
			name:   "tty preserves unrecognized data and long lines",
			tty:    true,
			args:   []string{"--timezone=Asia/Taipei"},
			input:  "Error grabbing logs: bad line\n" + stamp + " " + strings.Repeat("x", 128*1024) + "\n" + stamp + " last\npartial",
			stdout: "Error grabbing logs: bad line\n" + local + " " + strings.Repeat("x", 128*1024) + "\n" + local + " last\npartial",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := test.NewFakeCli(&fakeClient{
				inspectFunc: func(string) (client.ContainerInspectResult, error) {
					return client.ContainerInspectResult{Container: container.InspectResponse{
						ID:     "id",
						Config: &container.Config{Tty: tc.tty},
					}}, nil
				},
				logFunc: func(id string, opts client.ContainerLogsOptions) (client.ContainerLogsResult, error) {
					assert.Equal(t, id, "id")
					assert.Assert(t, opts.Timestamps)
					return mockContainerLogsResult(tc.input), nil
				},
			})
			cmd := newLogsCommand(cli)
			cmd.SetArgs(append(tc.args, "mycontainer"))
			assert.NilError(t, cmd.Execute())
			assert.Equal(t, cli.OutBuffer().String(), tc.stdout)
			assert.Equal(t, cli.ErrBuffer().String(), tc.stderr)
		})
	}
}

func TestLogsInvalidTimezone(t *testing.T) {
	cmd := newLogsCommand(test.NewFakeCli(&fakeClient{}))
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--timezone=Invalid/Zone", "mycontainer"})
	assert.ErrorContains(t, cmd.Execute(), "Invalid/Zone")
}

func TestLogTimestampWriterTTY(t *testing.T) {
	const entry = "2025-02-01T13:15:42.100000000+05:30 data"
	const converted = "2025-02-01T07:45:42.100000000Z data"
	var out bytes.Buffer
	w := &logTimestampWriter{dst: &out, location: time.UTC}
	// Exercise all splits within both the timestamp and the message.
	src := iotest.OneByteReader(strings.NewReader(entry + "\n" + entry))
	assert.NilError(t, w.copyTTY(src))
	assert.Equal(t, out.String(), converted+"\n"+converted)

	out.Reset()
	readErr := errors.New("lost connection")
	err := w.copyTTY(io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(readErr)))
	assert.ErrorIs(t, err, readErr)
	assert.Equal(t, out.String(), "partial")
}

func TestLogTimestampWriterOutputError(t *testing.T) {
	r, p := io.Pipe()
	assert.NilError(t, r.Close())
	w := &logTimestampWriter{dst: p, location: time.UTC}
	_, err := w.Write([]byte("2025-02-01T13:15:42.100000000+05:30 data"))
	assert.ErrorIs(t, err, io.ErrClosedPipe)

	w.dst = shortLogWriter{}
	assert.ErrorIs(t, w.copyTTY(strings.NewReader("partial")), io.ErrShortWrite)
}

type shortLogWriter struct{}

func (shortLogWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }
