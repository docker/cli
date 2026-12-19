//go:build !windows

package container

import (
	"context"
	"testing"
	"time"

	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/internal/test"
	"golang.org/x/sys/unix"
)

// TestMonitorTtySizeResizeDuringInitialRequest verifies that a SIGWINCH
// received while the initial resize request is in flight triggers another
// resize once that request completes.
func TestMonitorTtySizeResizeDuringInitialRequest(t *testing.T) {
	initialStarted := make(chan struct{})
	releaseInitial := make(chan struct{})
	resized := make(chan struct{}, 1)
	var calls int
	resizeTtyFunc := func(context.Context, command.Cli, string, bool) error {
		calls++
		if calls == 1 {
			close(initialStarted)
			<-releaseInitial
			return nil
		}
		select {
		case resized <- struct{}{}:
		default:
		}
		return nil
	}

	cli := test.NewFakeCli(&fakeClient{})
	done := make(chan struct{})
	go func() {
		monitorTtySize(context.Background(), cli, "container-id", false, resizeTtyFunc)
		close(done)
	}()

	<-initialStarted
	if err := unix.Kill(unix.Getpid(), unix.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	// Give the signal time to be delivered while the initial request is
	// still blocked.
	time.Sleep(100 * time.Millisecond)
	close(releaseInitial)
	<-done

	select {
	case <-resized:
	case <-time.After(5 * time.Second):
		t.Fatal("resize during the initial request was not propagated")
	}
}
