package container

import (
	"testing"
	"testing/synctest"

	"github.com/docker/cli/internal/test"
	"gotest.tools/v3/assert"
)

func TestMonitorTtySizeStopsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := test.NewFakeCli(&fakeClient{})
		assert.NilError(t, MonitorTtySize(t.Context(), cli, "exec-id", true))

		// Wait for the poller to block. When the test returns, t.Context()
		// is canceled and synctest checks that the goroutine exits.
		synctest.Wait()
	})
}
