package container

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestInitTTYSizeErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		expectedSize := client.ConsoleSize{Height: 1024, Width: 768}

		getSize := func() client.ConsoleSize {
			return expectedSize
		}
		resize := func(ctx context.Context, size client.ConsoleSize) error {
			calls++
			assert.Check(t, is.Equal(size, expectedSize))
			return errdefs.ErrNotFound.WithMessage("no such exec")
		}

		initTTYSize(t.Context(), getSize, resize)
		time.Sleep(550 * time.Millisecond)
		synctest.Wait()

		assert.Check(t, is.Equal(calls, 11))
	})
}
