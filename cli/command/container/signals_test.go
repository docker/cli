package container

import (
	"context"
	"os"
	"testing"
	"testing/synctest"

	"github.com/moby/moby/client"
	"github.com/moby/sys/signal"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

// TestForwardSignals verifies that ForwardAllSignals forwards pending
// signals in order before returning when the channel is closed.
func TestForwardSignals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var received []string
		apiClient := &fakeClient{containerKillFunc: func(ctx context.Context, container string, options client.ContainerKillOptions) (client.ContainerKillResult, error) {
			assert.Check(t, is.Equal(container, t.Name()))
			received = append(received, options.Signal)
			return client.ContainerKillResult{}, nil
		}}

		sigc := make(chan os.Signal, 2)
		sigc <- signal.SignalMap["INT"]
		sigc <- signal.SignalMap["TERM"]
		close(sigc)

		ForwardAllSignals(t.Context(), apiClient, t.Name(), sigc)

		assert.Check(t, is.DeepEqual(received, []string{"INT", "TERM"}))
	})
}
