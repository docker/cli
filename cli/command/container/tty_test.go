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

// TestMonitorTTYSizeChangesRetries verifies that a failed initial
// resize is retried up to ten times.
func TestMonitorTTYSizeChangesRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		expectedSize := client.ConsoleSize{Height: 1024, Width: 768}
		getSize := func() client.ConsoleSize {
			return expectedSize
		}
		resize := func(ctx context.Context, size client.ConsoleSize) error {
			calls++
			assert.Check(t, is.Equal(size, expectedSize))
			return errdefs.ErrNotFound.WithMessage("no such exec")
		}

		changes := make(chan struct{}, 1)
		monitorTTYSizeChanges(ctx, getSize, resize, changes, func() {})

		time.Sleep(550 * time.Millisecond)
		synctest.Wait()

		assert.Check(t, is.Equal(calls, 11))
	})
}

// TestMonitorTTYSizeChangesDuringInitialResize verifies that a size
// change during the initial resize request is not lost.
//
// Regression test for https://github.com/docker/cli/issues/7606
func TestMonitorTTYSizeChangesDuringInitialResize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		current := client.ConsoleSize{Height: 24, Width: 80}
		var sizes []client.ConsoleSize
		changes := make(chan struct{}, 1)

		getSize := func() client.ConsoleSize {
			return current
		}
		resize := func(ctx context.Context, size client.ConsoleSize) error {
			sizes = append(sizes, size)
			if len(sizes) == 1 {
				// Simulate a terminal resize while the initial
				// request is in progress.
				current = client.ConsoleSize{Height: 48, Width: 120}
				changes <- struct{}{}
			}
			return nil
		}

		monitorTTYSizeChanges(ctx, getSize, resize, changes, func() {})
		synctest.Wait()

		assert.Check(t, is.DeepEqual(sizes, []client.ConsoleSize{
			{Height: 24, Width: 80},
			{Height: 48, Width: 120},
		}))
	})
}

// TestMonitorTTYSizeChangesDuringRetry verifies that initial resize
// retries use the latest terminal dimensions and that pending
// notifications do not result in redundant resize requests.
func TestMonitorTTYSizeChangesDuringRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		current := client.ConsoleSize{Height: 24, Width: 80}
		var sizes []client.ConsoleSize
		changes := make(chan struct{}, 1)

		getSize := func() client.ConsoleSize {
			return current
		}
		resize := func(ctx context.Context, size client.ConsoleSize) error {
			sizes = append(sizes, size)
			if len(sizes) == 1 {
				return errdefs.ErrNotFound
			}
			return nil
		}

		monitorTTYSizeChanges(ctx, getSize, resize, changes, func() {})
		synctest.Wait()

		current = client.ConsoleSize{Height: 48, Width: 120}
		changes <- struct{}{}

		// Notifications must not trigger resize requests while
		// initialization is being retried.
		synctest.Wait()
		assert.Check(t, is.DeepEqual(sizes, []client.ConsoleSize{
			{Height: 24, Width: 80},
		}))

		time.Sleep(10 * time.Millisecond)
		synctest.Wait()

		assert.Check(t, is.DeepEqual(sizes, []client.ConsoleSize{
			{Height: 24, Width: 80},
			{Height: 48, Width: 120},
		}))
	})
}

// TestMonitorTTYSizeChangesSkipUnchanged verifies that notifications
// do not trigger resize requests if the dimensions are unchanged.
func TestMonitorTTYSizeChangesSkipUnchanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		current := client.ConsoleSize{Height: 24, Width: 80}
		var calls int
		changes := make(chan struct{}, 1)

		getSize := func() client.ConsoleSize {
			return current
		}
		resize := func(context.Context, client.ConsoleSize) error {
			calls++
			return nil
		}

		monitorTTYSizeChanges(ctx, getSize, resize, changes, func() {})

		changes <- struct{}{}
		synctest.Wait()
		assert.Check(t, is.Equal(calls, 1))

		current = client.ConsoleSize{Height: 48, Width: 120}
		changes <- struct{}{}
		synctest.Wait()
		assert.Check(t, is.Equal(calls, 2))

		changes <- struct{}{}
		synctest.Wait()
		assert.Check(t, is.Equal(calls, 2))
	})
}

// TestMonitorTTYSizeChangesFailedResize verifies that a failed resize
// does not prevent subsequent attempts with the same dimensions.
func TestMonitorTTYSizeChangesFailedResize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		current := client.ConsoleSize{Height: 24, Width: 80}
		var calls int
		changes := make(chan struct{}, 1)

		getSize := func() client.ConsoleSize {
			return current
		}
		resize := func(context.Context, client.ConsoleSize) error {
			calls++
			if calls == 2 {
				return errdefs.ErrUnavailable
			}
			return nil
		}

		monitorTTYSizeChanges(ctx, getSize, resize, changes, func() {})

		current = client.ConsoleSize{Height: 48, Width: 120}
		changes <- struct{}{}
		synctest.Wait()
		assert.Check(t, is.Equal(calls, 2))

		// Retry the failed resize with the same dimensions.
		changes <- struct{}{}
		synctest.Wait()
		assert.Check(t, is.Equal(calls, 3))

		// The resize succeeded, so subsequent notifications
		// with unchanged dimensions are ignored.
		changes <- struct{}{}
		synctest.Wait()
		assert.Check(t, is.Equal(calls, 3))
	})
}

// TestMonitorTTYSizeChangesCancellation verifies that cancellation
// stops monitoring and releases the notification source.
func TestMonitorTTYSizeChangesCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		current := client.ConsoleSize{Height: 24, Width: 80}
		var calls int
		var stopped bool
		changes := make(chan struct{}, 1)

		getSize := func() client.ConsoleSize {
			return current
		}
		resize := func(context.Context, client.ConsoleSize) error {
			calls++
			return nil
		}
		stop := func() {
			stopped = true
		}

		monitorTTYSizeChanges(ctx, getSize, resize, changes, stop)

		cancel()
		synctest.Wait()
		assert.Check(t, stopped, "notification source should be stopped")

		// Change the dimensions so deduplication cannot mask
		// a failure to stop monitoring.
		current = client.ConsoleSize{Height: 48, Width: 120}
		changes <- struct{}{}
		synctest.Wait()

		assert.Check(t, is.Equal(calls, 1))
	})
}
