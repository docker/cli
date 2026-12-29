package container

import (
	"strings"
	"testing"
	"time"

	"github.com/docker/cli/e2e/internal/fixtures"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/icmd"
)

func TestContainerLogsTimezone(t *testing.T) {
	result := icmd.RunCommand("docker", "run", "-d", fixtures.AlpineImage, "echo", "hello")
	result.Assert(t, icmd.Success)
	id := strings.TrimSpace(result.Stdout())
	t.Cleanup(func() {
		icmd.RunCommand("docker", "rm", "-f", id).Assert(t, icmd.Success)
	})
	icmd.RunCommand("docker", "wait", id).Assert(t, icmd.Success)

	result = icmd.RunCommand("docker", "container", "logs", "--timestamps", id)
	result.Assert(t, icmd.Success)
	stamp, _, _ := strings.Cut(result.Stdout(), " ")
	original, err := time.Parse(time.RFC3339Nano, stamp)
	assert.NilError(t, err)

	result = icmd.RunCommand("docker", "logs", "--timezone", "Asia/Taipei", id)
	result.Assert(t, icmd.Success)
	want := original.In(time.FixedZone("Taipei", 8*60*60)).Format("2006-01-02T15:04:05.000000000Z07:00")
	assert.Equal(t, result.Stdout(), want+" hello\n")
}
