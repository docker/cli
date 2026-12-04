package context

import (
	"io"
	"testing"

	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/context/docker"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestUpdateDescriptionOnly(t *testing.T) {
	cli := makeFakeCli(t)
	err := runCreate(cli, "test", createOptions{
		endpoint: map[string]string{},
	})
	assert.NilError(t, err)
	cli.OutBuffer().Reset()
	cli.ErrBuffer().Reset()
	assert.NilError(t, runUpdate(cli, "test", updateOptions{
		description:        "description",
		descriptionChanged: true,
	}))
	c, err := cli.ContextStore().GetMetadata("test")
	assert.NilError(t, err)
	dc, err := command.GetDockerContext(c)
	assert.NilError(t, err)
	assert.Equal(t, dc.Description, "description")

	assert.Equal(t, "test\n", cli.OutBuffer().String())
	assert.Equal(t, "Successfully updated context \"test\"\n", cli.ErrBuffer().String())
}

func TestUpdateDescriptionFlag(t *testing.T) {
	tests := []struct {
		doc                 string
		args                []string
		expectedDescription string
	}{
		{
			doc:                 "description not set keeps existing description",
			args:                []string{"test"},
			expectedDescription: "description of test",
		},
		{
			doc:                 "empty description clears existing description",
			args:                []string{"test", "--description="},
			expectedDescription: "",
		},
		{
			doc:                 "empty description as separate argument clears existing description",
			args:                []string{"test", "--description", ""},
			expectedDescription: "",
		},
		{
			doc:                 "description replaces existing description",
			args:                []string{"test", "--description=new description"},
			expectedDescription: "new description",
		},
	}
	for _, tc := range tests {
		t.Run(tc.doc, func(t *testing.T) {
			cli := makeFakeCli(t)
			createTestContext(t, cli, "test", nil)
			cmd := newUpdateCommand(cli)
			cmd.SetArgs(tc.args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			assert.NilError(t, cmd.Execute())

			c, err := cli.ContextStore().GetMetadata("test")
			assert.NilError(t, err)
			dc, err := command.GetDockerContext(c)
			assert.NilError(t, err)
			assert.Equal(t, dc.Description, tc.expectedDescription)
		})
	}
}

func TestUpdateDockerOnly(t *testing.T) {
	cli := makeFakeCli(t)
	createTestContext(t, cli, "test", nil)
	assert.NilError(t, runUpdate(cli, "test", updateOptions{
		endpoint: map[string]string{
			keyHost: "tcp://some-host",
		},
	}))
	c, err := cli.ContextStore().GetMetadata("test")
	assert.NilError(t, err)
	dc, err := command.GetDockerContext(c)
	assert.NilError(t, err)
	assert.Equal(t, dc.Description, "description of test")
	assert.Check(t, is.Contains(c.Endpoints, docker.DockerEndpoint))
	assert.Equal(t, c.Endpoints[docker.DockerEndpoint].(docker.EndpointMeta).Host, "tcp://some-host")
}

func TestUpdateInvalidDockerHost(t *testing.T) {
	cli := makeFakeCli(t)
	err := runCreate(cli, "test", createOptions{
		endpoint: map[string]string{},
	})
	assert.NilError(t, err)
	err = runUpdate(cli, "test", updateOptions{
		endpoint: map[string]string{
			keyHost: "some///invalid/host",
		},
	})
	assert.ErrorContains(t, err, "unable to parse docker host")
}
