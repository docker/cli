package image

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/api/types/auxprogress"
	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"gotest.tools/v3/assert"
)

func TestNewPushCommandErrors(t *testing.T) {
	testCases := []struct {
		name          string
		args          []string
		expectedError string
		imagePushFunc func(ref string, options client.ImagePushOptions) (client.ImagePushResponse, error)
	}{
		{
			name:          "wrong-args",
			args:          []string{},
			expectedError: "requires 1 argument",
		},
		{
			name:          "invalid-name",
			args:          []string{"UPPERCASE_REPO"},
			expectedError: "invalid reference format: repository name (library/UPPERCASE_REPO) must be lowercase",
		},
		{
			name:          "push-failed",
			args:          []string{"image:repo"},
			expectedError: "failed to push",
			imagePushFunc: func(ref string, options client.ImagePushOptions) (client.ImagePushResponse, error) {
				return nil, errors.New("failed to push")
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cli := test.NewFakeCli(&fakeClient{imagePushFunc: tc.imagePushFunc})
			cmd := newPushCommand(cli)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tc.args)
			assert.ErrorContains(t, cmd.Execute(), tc.expectedError)
		})
	}
}

func TestNewPushCommandSuccess(t *testing.T) {
	testCases := []struct {
		name   string
		args   []string
		output string
	}{
		{
			name: "push",
			args: []string{"image:tag"},
		},
		{
			name: "push quiet",
			args: []string{"--quiet", "image:tag"},
			output: `docker.io/library/image:tag
`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cli := test.NewFakeCli(&fakeClient{
				imagePushFunc: func(ref string, options client.ImagePushOptions) (client.ImagePushResponse, error) {
					// FIXME(thaJeztah): how to mock this?
					return fakeStreamResult{ReadCloser: http.NoBody}, nil
				},
			})
			cmd := newPushCommand(cli)
			cmd.SetOut(cli.OutBuffer())
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tc.args)
			assert.NilError(t, cmd.Execute())
			if tc.output != "" {
				assert.Equal(t, tc.output, cli.OutBuffer().String())
			}
		})
	}
}

func TestRunPushRespectsNoColorForAuxNotes(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	cli := test.NewFakeCli(&fakeClient{
		imagePushFunc: func(ref string, options client.ImagePushOptions) (client.ImagePushResponse, error) {
			aux, err := json.Marshal(auxprogress.ManifestPushedInsteadOfIndex{
				ManifestPushedInsteadOfIndex: true,
				OriginalIndex:                ocispec.Descriptor{Digest: "sha256:1111111111111111111111111111111111111111111111111111111111111111"},
				SelectedManifest:             ocispec.Descriptor{Digest: "sha256:2222222222222222222222222222222222222222222222222222222222222222"},
			})
			assert.NilError(t, err)
			var buf bytes.Buffer
			buf.WriteString(`{"aux":`)
			buf.Write(aux)
			buf.WriteString("}\n")
			return fakeStreamResult{ReadCloser: io.NopCloser(&buf)}, nil
		},
	})
	cli.Out().SetIsTerminal(true)

	err := runPush(t.Context(), cli, pushOptions{remote: "image:tag"})
	assert.NilError(t, err)

	out := cli.OutBuffer().String()
	assert.Assert(t, strings.Contains(out, "sha256:1111111111111111111111111111111111111111111111111111111111111111 -> sha256:2222222222222222222222222222222222222222222222222222222222222222"))
	assert.Assert(t, !strings.Contains(out, "\x1b["), "output should not contain ANSI escape codes, output: %s", out)
}

func TestRunPushInvalidPlatform(t *testing.T) {
	cli := test.NewFakeCli(&fakeClient{})
	err := runPush(t.Context(), cli, pushOptions{
		remote:   "image:tag",
		platform: "invalid/platform/extra/parts",
	})
	assert.ErrorContains(t, err, "cannot parse platform specifier")
	assert.Equal(t, cli.ErrBuffer().String(), "Invalid platform invalid/platform/extra/parts\n")
}
