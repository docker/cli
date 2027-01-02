package stack

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/docker/cli/cli/compose/loader"
	composetypes "github.com/docker/cli/cli/compose/types"
	"github.com/docker/cli/internal/test"
	"gotest.tools/v3/assert"
)

func TestConfigWithEmptyComposeFile(t *testing.T) {
	cmd := newConfigCommand(test.NewFakeCli(&fakeClient{}))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	assert.ErrorContains(t, cmd.Execute(), `specify a Compose file`)
}

func TestConfigMergeInterpolation(t *testing.T) {
	tests := []struct {
		name              string
		skipInterpolation bool
		fileOne           string
		fileTwo           string
		expected          string
	}{
		{
			name:              "With Interpolation",
			skipInterpolation: false,
			fileOne: `version: "3.7"
services:
  foo:
    image: busybox:latest
    command: cat file1.txt
`,
			fileTwo: `version: "3.7"
services:
  foo:
    image: busybox:${VERSION}
    command: cat file2.txt
`,
			expected: `version: "3.7"
services:
  foo:
    command:
      - cat
      - file2.txt
    image: busybox:1.0
`,
		},
		{
			name:              "Without Interpolation",
			skipInterpolation: true,
			fileOne: `version: "3.7"
services:
  foo:
    image: busybox:latest
    command: cat file1.txt
`,
			fileTwo: `version: "3.7"
services:
  foo:
    image: busybox:${VERSION}
    command: cat file2.txt
`,
			expected: `version: "3.7"
services:
  foo:
    command:
      - cat
      - file2.txt
    image: busybox:${VERSION}
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			firstConfigData, err := loader.ParseYAML([]byte(tc.fileOne))
			assert.Check(t, err)
			secondConfigData, err := loader.ParseYAML([]byte(tc.fileTwo))
			assert.Check(t, err)

			actual, err := outputConfig(composetypes.ConfigDetails{
				ConfigFiles: []composetypes.ConfigFile{
					{Config: firstConfigData, Filename: "firstConfig"},
					{Config: secondConfigData, Filename: "secondConfig"},
				},
				Environment: map[string]string{
					"VERSION": "1.0",
				},
			}, tc.skipInterpolation)
			assert.Check(t, err)
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestConfigMergeSecretTargets(t *testing.T) {
	base := `version: "3.7"
services:
  app:
    image: busybox:latest
    secrets:
      - source: app_secret
        target: primary
      - source: app_secret
        target: secondary
secrets:
  app_secret:
    external: true
`
	override := `version: "3.7"
services:
  app:
    environment:
      HELLO: WORLD
`
	dir := t.TempDir()
	basePath := filepath.Join(dir, "base.yml")
	overridePath := filepath.Join(dir, "override.yml")
	assert.NilError(t, os.WriteFile(basePath, []byte(base), 0o600))
	assert.NilError(t, os.WriteFile(overridePath, []byte(override), 0o600))

	cli := test.NewFakeCli(&fakeClient{})
	cmd := newConfigCommand(cli)
	cmd.SetArgs([]string{"-c", basePath, "-c", overridePath})
	assert.NilError(t, cmd.Execute())

	merged, err := loader.ParseYAML(cli.OutBuffer().Bytes())
	assert.NilError(t, err)
	services := merged["services"].(map[string]any)
	app := services["app"].(map[string]any)
	assert.DeepEqual(t, app["secrets"], []any{
		map[string]any{"source": "app_secret", "target": "primary"},
		map[string]any{"source": "app_secret", "target": "secondary"},
	})
	assert.DeepEqual(t, app["environment"], map[string]any{"HELLO": "WORLD"})
}
