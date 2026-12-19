package container

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
)

func TestNewAttachCommandErrors(t *testing.T) {
	testCases := []struct {
		name                 string
		args                 []string
		expectedError        string
		containerInspectFunc func(img string) (client.ContainerInspectResult, error)
		containerAttachFunc  func(context.Context, string, client.ContainerAttachOptions) (client.ContainerAttachResult, error)
	}{
		{
			name:          "client-error",
			args:          []string{"5cb5bb5e4a3b"},
			expectedError: "something went wrong",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{}, errors.New("something went wrong")
			},
		},
		{
			name:          "invalid-detach-keys",
			args:          []string{"--detach-keys", "shift-b", "5cb5bb5e4a3b"},
			expectedError: "invalid detach keys (shift-b):",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{}, errors.New("something went wrong")
			},
		},
		{
			name:          "client-stopped",
			args:          []string{"5cb5bb5e4a3b"},
			expectedError: "cannot attach to a stopped container",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{
					Container: container.InspectResponse{
						State: &container.State{
							Running: false,
						},
					},
				}, nil
			},
		},
		{
			name:          "client-paused",
			args:          []string{"5cb5bb5e4a3b"},
			expectedError: "cannot attach to a paused container",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{
					Container: container.InspectResponse{
						State: &container.State{
							Running: true,
							Paused:  true,
						},
					},
				}, nil
			},
		},
		{
			name:          "client-restarting",
			args:          []string{"5cb5bb5e4a3b"},
			expectedError: "cannot attach to a restarting container",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{
					Container: container.InspectResponse{
						State: &container.State{
							Running:    true,
							Paused:     false,
							Restarting: true,
						},
					},
				}, nil
			},
		},
		{
			name:          "tty-without-open-stdin",
			args:          []string{"5cb5bb5e4a3b"},
			expectedError: "attach called without stdin",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{
					Container: container.InspectResponse{
						State: &container.State{Running: true},
						Config: &container.Config{
							Tty:       true,
							OpenStdin: false,
						},
					},
				}, nil
			},
			containerAttachFunc: func(ctx context.Context, containerID string, options client.ContainerAttachOptions) (client.ContainerAttachResult, error) {
				if options.Stdin {
					return client.ContainerAttachResult{}, errors.New("unexpected stdin attachment")
				}
				return client.ContainerAttachResult{}, errors.New("attach called without stdin")
			},
		},
		{
			name:          "tty-with-open-stdin",
			args:          []string{"5cb5bb5e4a3b"},
			expectedError: "cannot attach stdin to a TTY-enabled container because stdin is not a terminal",
			containerInspectFunc: func(containerID string) (client.ContainerInspectResult, error) {
				return client.ContainerInspectResult{
					Container: container.InspectResponse{
						State: &container.State{Running: true},
						Config: &container.Config{
							Tty:       true,
							OpenStdin: true,
						},
					},
				}, nil
			},
			containerAttachFunc: func(ctx context.Context, containerID string, options client.ContainerAttachOptions) (client.ContainerAttachResult, error) {
				return client.ContainerAttachResult{}, errors.New("unexpected attach call")
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newAttachCommand(test.NewFakeCli(&fakeClient{
				inspectFunc:         tc.containerInspectFunc,
				containerAttachFunc: tc.containerAttachFunc,
			}))
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tc.args)
			assert.ErrorContains(t, cmd.Execute(), tc.expectedError)
		})
	}
}

func TestGetExitStatus(t *testing.T) {
	expectedErr := errors.New("unexpected error")

	testcases := []struct {
		result        *container.WaitResponse
		err           error
		expectedError error
	}{
		{
			result: &container.WaitResponse{
				StatusCode: 0,
			},
		},
		{
			err:           expectedErr,
			expectedError: expectedErr,
		},
		{
			result: &container.WaitResponse{
				Error: &container.WaitExitError{Message: expectedErr.Error()},
			},
			expectedError: expectedErr,
		},
		{
			result: &container.WaitResponse{
				StatusCode: 15,
			},
			expectedError: cli.StatusError{StatusCode: 15},
		},
	}

	for _, testcase := range testcases {
		errC := make(chan error, 1)
		resultC := make(chan container.WaitResponse, 1)
		if testcase.err != nil {
			errC <- testcase.err
		}
		if testcase.result != nil {
			resultC <- *testcase.result
		}

		err := getExitStatus(client.ContainerWaitResult{
			Result: resultC,
			Error:  errC,
		})

		if testcase.expectedError == nil {
			assert.NilError(t, err)
		} else {
			assert.Error(t, err, testcase.expectedError.Error())
		}
	}
}
