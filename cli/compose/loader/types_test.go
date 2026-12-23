package loader

import (
	"encoding/json"
	"os"
	"testing"

	"go.yaml.in/yaml/v4"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/golden"
)

func TestMarshallConfig(t *testing.T) {
	workingDir := "/foo"
	homeDir := "/bar"
	cfg := fullExampleConfig(workingDir, homeDir)

	out, err := yaml.Dump(cfg, yaml.WithV3Defaults(), yaml.WithIndent(2), yaml.WithLineWidth(-1))
	assert.NilError(t, err)
	golden.Assert(t, string(out), "full-example.yaml.golden")

	// Make sure the expected can be parsed.
	yamlData, err := os.ReadFile("testdata/full-example.yaml.golden")
	assert.NilError(t, err)
	dict, err := ParseYAML(yamlData)
	assert.NilError(t, err)
	_, err = Load(buildConfigDetails(dict, map[string]string{}))
	assert.NilError(t, err)
}

func TestJSONMarshallConfig(t *testing.T) {
	workingDir := "/foo"
	homeDir := "/bar"
	cfg := fullExampleConfig(workingDir, homeDir)
	actual, err := json.MarshalIndent(cfg, "", "  ")
	assert.NilError(t, err)
	golden.Assert(t, string(actual), "full-example.json.golden")

	jsonData, err := os.ReadFile("testdata/full-example.json.golden")
	assert.NilError(t, err)
	dict, err := ParseYAML(jsonData)
	assert.NilError(t, err)
	_, err = Load(buildConfigDetails(dict, map[string]string{}))
	assert.NilError(t, err)
}
