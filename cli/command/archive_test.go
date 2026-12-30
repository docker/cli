package command_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/streams"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/fs"
)

func TestWriteArchiveCanceled(t *testing.T) {
	dir := fs.NewDir(t, "archive-test")
	defer dir.Remove()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := command.WriteArchive(ctx, streams.NewOut(io.Discard), dir.Join("backup.tar"), "save image", func() (io.ReadCloser, error) {
		// A canceled request may end with EOF instead of a read error.
		cancel()
		return io.NopCloser(strings.NewReader("partial")), nil
	})
	assert.ErrorIs(t, err, context.Canceled)
	assert.Assert(t, fs.Equal(dir.Path(), fs.Expected(t)))
}
