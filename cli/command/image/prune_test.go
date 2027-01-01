package image

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/docker/cli/cli/config/configfile"
	"github.com/docker/cli/cli/streams"
	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
	"gotest.tools/v3/golden"
)

func TestNewPruneCommandErrors(t *testing.T) {
	testCases := []struct {
		name           string
		args           []string
		expectedError  string
		imagePruneFunc func(client.ImagePruneOptions) (client.ImagePruneResult, error)
	}{
		{
			name:          "wrong-args",
			args:          []string{"something"},
			expectedError: "accepts no arguments",
		},
		{
			name:          "prune-error",
			args:          []string{"--force"},
			expectedError: "something went wrong",
			imagePruneFunc: func(client.ImagePruneOptions) (client.ImagePruneResult, error) {
				return client.ImagePruneResult{}, errors.New("something went wrong")
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newPruneCommand(test.NewFakeCli(&fakeClient{
				imagePruneFunc: tc.imagePruneFunc,
			}))
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tc.args)
			assert.ErrorContains(t, cmd.Execute(), tc.expectedError)
		})
	}
}

func TestNewPruneCommandSuccess(t *testing.T) {
	testCases := []struct {
		name           string
		args           []string
		imagePruneFunc func(client.ImagePruneOptions) (client.ImagePruneResult, error)
	}{
		{
			name: "all",
			args: []string{"--all"},
			imagePruneFunc: func(opts client.ImagePruneOptions) (client.ImagePruneResult, error) {
				assert.Check(t, opts.Filters["dangling"]["false"])
				return client.ImagePruneResult{}, nil
			},
		},
		{
			name: "force-deleted",
			args: []string{"--force"},
			imagePruneFunc: func(opts client.ImagePruneOptions) (client.ImagePruneResult, error) {
				assert.Check(t, opts.Filters["dangling"]["true"])
				return client.ImagePruneResult{
					Report: image.PruneReport{
						ImagesDeleted:  []image.DeleteResponse{{Deleted: "image1"}},
						SpaceReclaimed: 1,
					},
				}, nil
			},
		},
		{
			name: "label-filter",
			args: []string{"--force", "--filter", "label=foobar"},
			imagePruneFunc: func(opts client.ImagePruneOptions) (client.ImagePruneResult, error) {
				assert.Check(t, opts.Filters["label"]["foobar"])
				return client.ImagePruneResult{}, nil
			},
		},
		{
			name: "force-untagged",
			args: []string{"--force"},
			imagePruneFunc: func(opts client.ImagePruneOptions) (client.ImagePruneResult, error) {
				assert.Check(t, opts.Filters["dangling"]["true"])
				return client.ImagePruneResult{
					Report: image.PruneReport{
						ImagesDeleted:  []image.DeleteResponse{{Untagged: "image1"}},
						SpaceReclaimed: 2,
					},
				}, nil
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cli := test.NewFakeCli(&fakeClient{imagePruneFunc: tc.imagePruneFunc})
			// when prompted, answer "Y" to confirm the prune.
			// will not be prompted if --force is used.
			cli.SetIn(streams.NewIn(io.NopCloser(strings.NewReader("Y\n"))))
			cmd := newPruneCommand(cli)
			cmd.SetOut(io.Discard)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			assert.NilError(t, err)
			golden.Assert(t, cli.OutBuffer().String(), fmt.Sprintf("prune-command-success.%s.golden", tc.name))
		})
	}
}

func TestPrunePromptTermination(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	cli := test.NewFakeCli(&fakeClient{
		imagePruneFunc: func(client.ImagePruneOptions) (client.ImagePruneResult, error) {
			return client.ImagePruneResult{}, errors.New("fakeClient imagePruneFunc should not be called")
		},
	})
	cmd := newPruneCommand(cli)
	cmd.SetArgs([]string{})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	test.TerminatePrompt(ctx, t, cmd, cli)
}

func TestPrunePromptFilters(t *testing.T) {
	testCases := []struct {
		name         string
		args         []string
		pruneFilters []string
		expected     string
	}{
		{
			name: "no filters",
			expected: `WARNING! This will remove all dangling images.
Are you sure you want to continue? [y/N] `,
		},
		{
			name: "all without filters",
			args: []string{"--all"},
			expected: `WARNING! This will remove all images without at least one container associated to them.
Are you sure you want to continue? [y/N] `,
		},
		{
			name: "all with until filter",
			args: []string{"--all", "--filter", "until=240h"},
			expected: `WARNING! This will remove all images without at least one container associated to them.

  Items to be pruned will be filtered with:
  - until=240h

Are you sure you want to continue? [y/N] `,
		},
		{
			name: "cli and config filters",
			args: []string{"--filter", "until=24h", "--filter", "label=keep=true", "--filter", "label=app10", "--filter", "label=app2"},
			pruneFilters: []string{
				"label!=keep=true",
				"label!=protected=1",
				"label=app2",
				"label=build=100% ready=a=b",
				"label=message=first\u2028second",
				"label=note=first\nsecond",
				"label=owner=ops ",
				"label=stage=one\btwo",
				"invalid-without-equals",
			},
			expected: `WARNING! This will remove all dangling images.

  Items to be pruned will be filtered with:
  - label!=protected=1
  - label=app2
  - label=app10
  - label=build=100% ready=a=b
  - label=keep=true
  - "label=message=first\u2028second"
  - "label=note=first\nsecond"
  - "label=owner=ops "
  - "label=stage=one\btwo"
  - until=24h

Are you sure you want to continue? [y/N] `,
		},
		{
			name: "explicit dangling filter omitted",
			args: []string{"--filter", "dangling=false"},
			expected: `WARNING! This will remove all dangling images.
Are you sure you want to continue? [y/N] `,
		},
		{
			name:         "config dangling filter with until",
			args:         []string{"--all", "--filter", "until=240h"},
			pruneFilters: []string{"dangling=true"},
			expected: `WARNING! This will remove all images without at least one container associated to them.

  Items to be pruned will be filtered with:
  - until=240h

Are you sure you want to continue? [y/N] `,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cli := test.NewFakeCli(&fakeClient{
				imagePruneFunc: func(client.ImagePruneOptions) (client.ImagePruneResult, error) {
					return client.ImagePruneResult{}, errors.New("fakeClient imagePruneFunc should not be called")
				},
			})
			if len(tc.pruneFilters) > 0 {
				cli.SetConfigFile(&configfile.ConfigFile{
					PruneFilters: tc.pruneFilters,
				})
			}
			cmd := newPruneCommand(cli)
			cmd.SetArgs(tc.args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)

			assert.ErrorContains(t, cmd.Execute(), "image prune has been cancelled")
			assert.Check(t, is.Equal(tc.expected, cli.OutBuffer().String()))
		})
	}
}

func TestPruneForceFiltersRequest(t *testing.T) {
	testCases := []struct {
		name         string
		args         []string
		pruneFilters []string
		expected     client.Filters
	}{
		{
			name:         "all with until and config filters",
			args:         []string{"--force", "--all", "--filter", "until=240h", "--filter", "label=tmp"},
			pruneFilters: []string{"label!=tmp", "label!=keep"},
			expected:     client.Filters{}.Add("dangling", "false").Add("until", "240h").Add("label", "tmp").Add("label!", "keep"),
		},
		{
			name:     "explicit dangling filter preserved in request",
			args:     []string{"--force", "--filter", "dangling=false"},
			expected: client.Filters{}.Add("dangling", "false", "true"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			cli := test.NewFakeCli(&fakeClient{
				imagePruneFunc: func(opts client.ImagePruneOptions) (client.ImagePruneResult, error) {
					calls++
					assert.Check(t, is.DeepEqual(opts.Filters, tc.expected))
					return client.ImagePruneResult{}, nil
				},
			})
			if len(tc.pruneFilters) > 0 {
				cli.SetConfigFile(&configfile.ConfigFile{
					PruneFilters: tc.pruneFilters,
				})
			}
			cmd := newPruneCommand(cli)
			cmd.SetArgs(tc.args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)

			assert.NilError(t, cmd.Execute())
			assert.Check(t, is.Equal(calls, 1))
			assert.Check(t, is.Equal(cli.OutBuffer().String(), "Total reclaimed space: 0B\n"))
		})
	}
}
