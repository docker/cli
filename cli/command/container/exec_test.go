package container

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/cli/config/configfile"
	"github.com/docker/cli/cli/streams"
	"github.com/docker/cli/internal/test"
	"github.com/docker/cli/opts"
	"github.com/moby/moby/api/types"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
	"gotest.tools/v3/fs"
)

func withDefaultOpts(options ExecOptions) ExecOptions {
	options.Env = opts.NewListOpts(opts.ValidateEnv)
	options.EnvFile = opts.NewListOpts(nil)
	if len(options.Command) == 0 {
		options.Command = []string{"command"}
	}
	return options
}

func TestParseExec(t *testing.T) {
	content := `ONE=1
TWO=2
	`

	tmpFile := fs.NewFile(t, t.Name(), fs.WithContent(content))
	defer tmpFile.Remove()

	testcases := []struct {
		options    ExecOptions
		configFile configfile.ConfigFile
		expected   client.ExecCreateOptions
	}{
		{
			expected: client.ExecCreateOptions{
				Cmd:          []string{"command"},
				AttachStdout: true,
				AttachStderr: true,
			},
			options: withDefaultOpts(ExecOptions{}),
		},
		{
			expected: client.ExecCreateOptions{
				Cmd:          []string{"command1", "command2"},
				AttachStdout: true,
				AttachStderr: true,
			},
			options: withDefaultOpts(ExecOptions{
				Command: []string{"command1", "command2"},
			}),
		},
		{
			options: withDefaultOpts(ExecOptions{
				Interactive: true,
				TTY:         true,
				User:        "uid",
			}),
			expected: client.ExecCreateOptions{
				User:         "uid",
				AttachStdin:  true,
				AttachStdout: true,
				AttachStderr: true,
				TTY:          true,
				Cmd:          []string{"command"},
			},
		},
		{
			options: withDefaultOpts(ExecOptions{Detach: true}),
			expected: client.ExecCreateOptions{
				Cmd: []string{"command"},
			},
		},
		{
			options: withDefaultOpts(ExecOptions{
				TTY:         true,
				Interactive: true,
				Detach:      true,
			}),
			expected: client.ExecCreateOptions{
				TTY: true,
				Cmd: []string{"command"},
			},
		},
		{
			options:    withDefaultOpts(ExecOptions{Detach: true}),
			configFile: configfile.ConfigFile{DetachKeys: "ctrl-d,e"},
			expected: client.ExecCreateOptions{
				Cmd:        []string{"command"},
				DetachKeys: "ctrl-d,e",
			},
		},
		{
			options: withDefaultOpts(ExecOptions{
				Detach:     true,
				DetachKeys: "ctrl-a,b",
			}),
			configFile: configfile.ConfigFile{DetachKeys: "ctrl-d,e"},
			expected: client.ExecCreateOptions{
				Cmd:        []string{"command"},
				DetachKeys: "ctrl-a,b",
			},
		},
		{
			expected: client.ExecCreateOptions{
				Cmd:          []string{"command"},
				AttachStdout: true,
				AttachStderr: true,
				Env:          []string{"ONE=1", "TWO=2"},
			},
			options: func() ExecOptions {
				o := withDefaultOpts(ExecOptions{})
				_ = o.EnvFile.Set(tmpFile.Path())
				return o
			}(),
		},
		{
			expected: client.ExecCreateOptions{
				Cmd:          []string{"command"},
				AttachStdout: true,
				AttachStderr: true,
				Env:          []string{"ONE=1", "TWO=2", "ONE=override"},
			},
			options: func() ExecOptions {
				o := withDefaultOpts(ExecOptions{})
				_ = o.EnvFile.Set(tmpFile.Path())
				_ = o.Env.Set("ONE=override")
				return o
			}(),
		},
	}

	for i, testcase := range testcases {
		t.Run("test "+strconv.Itoa(i+1), func(t *testing.T) {
			execConfig, err := parseExec(testcase.options, &testcase.configFile)
			assert.NilError(t, err)
			assert.Check(t, is.DeepEqual(testcase.expected, *execConfig))
		})
	}
}

func TestParseExecErrors(t *testing.T) {
	t.Run("missing env-file", func(t *testing.T) {
		execOpts := withDefaultOpts(ExecOptions{})
		assert.Check(t, execOpts.EnvFile.Set("no-such-env-file"))
		execConfig, err := parseExec(execOpts, &configfile.ConfigFile{})
		assert.ErrorContains(t, err, "no-such-env-file")
		assert.Check(t, os.IsNotExist(err))
		assert.Check(t, execConfig == nil)
	})
	t.Run("invalid detach keys", func(t *testing.T) {
		execOpts := withDefaultOpts(ExecOptions{
			DetachKeys: "shift-a",
		})
		execConfig, err := parseExec(execOpts, &configfile.ConfigFile{})
		assert.Check(t, is.ErrorContains(err, "invalid detach keys (shift-a):"))
		assert.Check(t, is.Nil(execConfig))
	})
	t.Run("invalid detach keys in config file", func(t *testing.T) {
		execOpts := withDefaultOpts(ExecOptions{})
		execConfig, err := parseExec(execOpts, &configfile.ConfigFile{DetachKeys: "shift-a"})
		assert.Check(t, is.ErrorContains(err, "invalid detach keys (shift-a):"))
		assert.Check(t, is.Nil(execConfig))
	})
}

func TestRunExec(t *testing.T) {
	testcases := []struct {
		doc           string
		options       ExecOptions
		client        *fakeClient
		expectedError string
		expectedOut   string
		expectedErr   string
	}{
		{
			doc: "successful detach",
			options: withDefaultOpts(ExecOptions{
				Detach: true,
			}),
			client: &fakeClient{execCreateFunc: execCreateWithID},
		},
		{
			doc:     "inspect error",
			options: NewExecOptions(),
			client: &fakeClient{
				inspectFunc: func(string) (client.ContainerInspectResult, error) {
					return client.ContainerInspectResult{}, errors.New("failed inspect")
				},
			},
			expectedError: "failed inspect",
		},
		{
			doc:           "missing exec ID",
			options:       NewExecOptions(),
			expectedError: "exec ID empty",
			client:        &fakeClient{},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.doc, func(t *testing.T) {
			fakeCLI := test.NewFakeCli(testcase.client)

			err := RunExec(context.TODO(), fakeCLI, "the-container", testcase.options)
			if testcase.expectedError != "" {
				assert.ErrorContains(t, err, testcase.expectedError)
			} else if !assert.Check(t, err) {
				return
			}
			assert.Check(t, is.Equal(testcase.expectedOut, fakeCLI.OutBuffer().String()))
			assert.Check(t, is.Equal(testcase.expectedErr, fakeCLI.ErrBuffer().String()))
		})
	}
}

// TestRunExecDetach verifies that entering the detach key sequence during
// an interactive exec session returns success without inspecting the exec
// process's exit status.
func TestRunExecDetach(t *testing.T) {
	// TCP wraps errors from the input stream in a net.OpError.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NilError(t, err)
	defer func() { _ = listener.Close() }()

	conn, err := net.Dial("tcp", listener.Addr().String())
	assert.NilError(t, err)
	defer func() { _ = conn.Close() }()

	server, err := listener.Accept()
	assert.NilError(t, err)
	defer func() { _ = server.Close() }()

	fakeCLI := test.NewFakeCli(&fakeClient{
		execCreateFunc: execCreateWithID,
		execAttachFunc: func(string, client.ExecAttachOptions) (client.ExecAttachResult, error) {
			return client.ExecAttachResult{HijackedResponse: client.NewHijackedResponse(conn, types.MediaTypeRawStream)}, nil
		},
		execInspectFunc: func(string) (client.ExecInspectResult, error) {
			return client.ExecInspectResult{}, errors.New("detach should not inspect exec status")
		},
	})

	t.Setenv("NORAW", "1")
	// Send the default detach key sequence (Ctrl+P, Ctrl+Q).
	fakeCLI.SetIn(streams.NewIn(io.NopCloser(strings.NewReader("\x10\x11"))))
	fakeCLI.In().SetIsTerminal(true)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	assert.NilError(t, RunExec(ctx, fakeCLI, "the-container", withDefaultOpts(ExecOptions{
		Interactive: true,
		TTY:         true,
	})))
}

func execCreateWithID(_ string, _ client.ExecCreateOptions) (client.ExecCreateResult, error) {
	return client.ExecCreateResult{ID: "exec-id"}, nil
}

func TestGetExecExitStatus(t *testing.T) {
	execID := "the exec id"
	expectedErr := errors.New("unexpected error")

	testcases := []struct {
		inspectError  error
		exitCode      int
		expectedError error
	}{
		{
			inspectError: nil,
			exitCode:     0,
		},
		{
			inspectError:  expectedErr,
			expectedError: expectedErr,
		},
		{
			exitCode:      15,
			expectedError: cli.StatusError{StatusCode: 15},
		},
	}

	for _, testcase := range testcases {
		apiClient := &fakeClient{
			execInspectFunc: func(id string) (client.ExecInspectResult, error) {
				assert.Check(t, is.Equal(execID, id))
				return client.ExecInspectResult{ExitCode: testcase.exitCode}, testcase.inspectError
			},
		}
		err := getExecExitStatus(context.Background(), apiClient, execID)
		assert.Check(t, is.Equal(testcase.expectedError, err))
	}
}

func TestNewExecCommandErrors(t *testing.T) {
	testCases := []struct {
		name                 string
		args                 []string
		expectedError        string
		containerInspectFunc func(img string) (client.ContainerInspectResult, error)
	}{
		{
			name:          "client-error",
			args:          []string{"5cb5bb5e4a3b", "-t", "-i", "bash"},
			expectedError: "something went wrong",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{}, errors.New("something went wrong")
			},
		},
	}
	for _, tc := range testCases {
		fakeCLI := test.NewFakeCli(&fakeClient{inspectFunc: tc.containerInspectFunc})
		cmd := newExecCommand(fakeCLI)
		cmd.SetOut(io.Discard)
		cmd.SetArgs(tc.args)
		assert.ErrorContains(t, cmd.Execute(), tc.expectedError)
	}
}
