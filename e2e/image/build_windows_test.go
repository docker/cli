package image

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/docker/cli/v29/internal/test/environment"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/fs"
	"gotest.tools/v3/icmd"
)

func TestBuildFromWindowsJunction(t *testing.T) {
	environment.SkipIfDaemonNotLinux(t) // The test image uses FROM scratch.
	t.Setenv("DOCKER_BUILDKIT", "0")
	t.Setenv("GODEBUG", "")

	dir := fs.NewDir(t, "junction-build",
		fs.WithDir("context",
			fs.WithFile("Dockerfile", "FROM scratch\nCOPY marker /marker\n"),
			fs.WithFile("marker", "from the junction\n"),
		),
	)
	defer dir.Remove()

	icmd.RunCmd(icmd.Command("cmd.exe", "/d", "/c", "mklink", "/J", "junction", "context"), withWorkingDir(dir)).Assert(t, icmd.Success)
	iidfile := filepath.Join(dir.Path(), "iid")
	icmd.RunCommand("docker", "build", "--iidfile", iidfile, filepath.Join(dir.Path(), "junction")).Assert(t, icmd.Success)

	id, err := os.ReadFile(iidfile)
	assert.NilError(t, err)
	assert.Assert(t, len(id) > 0)
	icmd.RunCommand("docker", "image", "rm", string(id)).Assert(t, icmd.Success)
}
