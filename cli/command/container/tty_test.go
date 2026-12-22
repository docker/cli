package container

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestInitTTYSizeErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		cli := test.NewFakeCli(&fakeClient{
			containerExecResizeFunc: func(id string, options client.ExecResizeOptions) (client.ExecResizeResult, error) {
				calls++
				return client.ExecResizeResult{}, errdefs.ErrNotFound.WithMessage("no such exec")
			},
		})

		initTtySize(t.Context(), cli, "8mm8nn8tt8bb", true, func(ctx context.Context, cli command.Cli, id string, isExec bool) error {
			return resizeTTYTo(ctx, cli.Client(), id, 1024, 768, isExec)
		})
		time.Sleep(550 * time.Millisecond)
		synctest.Wait()

		assert.Check(t, is.Equal(calls, 11))
		const expectedError = "failed to resize tty, using default size\n"
		assert.Check(t, is.Equal(cli.ErrBuffer().String(), expectedError))
	})
}
