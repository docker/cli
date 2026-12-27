package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/docker/cli/cli/streams"
	"github.com/moby/sys/atomicwriter"
	"github.com/moby/sys/sequential"
)

// WriteArchive streams an image or container archive to stdout or a file.
// It opens the source only after validating the output destination.
func WriteArchive(ctx context.Context, stdout *streams.Out, path, action string, open func() (io.ReadCloser, error)) error {
	if path == "" {
		if stdout.IsTerminal() {
			return errors.New("cowardly refusing to save to a terminal. Use the -o flag or redirect")
		}
		_, err := copyArchive(stdout, open)
		return err
	}

	if err := validateArchivePath(path); err != nil {
		return fmt.Errorf("failed to %s: %w", action, err)
	}
	dest, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	tmp, err := sequential.CreateTemp(filepath.Dir(dest), ".tmp-"+filepath.Base(dest))
	if err != nil {
		return fmt.Errorf("failed to %s: %w", action, err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	n, err := copyArchive(tmp, open)
	if err != nil {
		return err
	}
	// Like atomicwriter, leave the destination untouched for an empty response.
	if n == 0 {
		return ctx.Err()
	}
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func copyArchive(dst io.Writer, open func() (io.ReadCloser, error)) (int64, error) {
	src, err := open()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	return io.Copy(dst, src)
}

func validateArchivePath(path string) error {
	// Keep atomicwriter's destination checks, including the normalized path.
	// Closing an unwritten writer discards it. Once a write succeeds there's
	// no way to abort on a subsequent read error, so stage the stream ourselves.
	check, err := atomicwriter.New(path, 0o600)
	if err != nil {
		return err
	}
	return check.Close()
}
