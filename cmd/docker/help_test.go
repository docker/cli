package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/docker/cli/cli-plugins/metadata"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/config"
	"github.com/docker/cli/cli/flags"
	"github.com/spf13/cobra"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func buildFakePlugin(t *testing.T, dir, name string) {
	t.Helper()

	srcDir := t.TempDir()
	err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module fakeplugin\n\ngo 1.21\n"), 0o600)
	assert.NilError(t, err)

	const src = `package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "docker-cli-plugin-metadata" {
		fmt.Print(` + "`" + `{"SchemaVersion":"0.1.0","Vendor":"Docker Inc.","Version":"v0.1.0","ShortDescription":"Docker Init"}` + "`" + `)
		return
	}
	if marker := os.Getenv("DOCKER_TEST_PLUGIN_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("invoked"), 0o600)
	}
	fmt.Println("FAKE PLUGIN HELP")
}
`
	err = os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(src), 0o600)
	assert.NilError(t, err)

	pluginPath := filepath.Join(dir, "docker-"+name)
	if runtime.GOOS == "windows" {
		pluginPath += ".exe"
	}

	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", pluginPath, ".")
	cmd.Dir = srcDir
	var env []string
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "GOFLAGS=") || strings.HasPrefix(e, "GOWORK=") || strings.HasPrefix(e, "GO111MODULE=") {
			continue
		}
		env = append(env, e)
	}
	cmd.Env = append(env, "GOFLAGS=", "GOWORK=off", "GO111MODULE=on")
	out, err := cmd.CombinedOutput()
	assert.NilError(t, err, "build fake plugin: %s", string(out))
}

func TestTryRunPluginHelp(t *testing.T) {
	originalConfig := config.Dir()
	t.Cleanup(func() { config.SetDir(originalConfig) })
	config.SetDir(t.TempDir())

	pluginDir := t.TempDir()
	buildFakePlugin(t, pluginDir, "init")

	dockerCli, err := command.NewDockerCli(command.WithBaseContext(t.Context()))
	assert.NilError(t, err)
	assert.NilError(t, dockerCli.Initialize(flags.NewClientOptions()))
	dockerCli.ConfigFile().CLIPluginsExtraDirs = []string{pluginDir}

	root := &cobra.Command{Use: "docker"}
	swarmCmd := &cobra.Command{Use: "swarm"}
	swarmCmd.AddCommand(&cobra.Command{Use: "init"})
	root.AddCommand(swarmCmd)
	root.AddCommand(&cobra.Command{
		Use: "init",
		Annotations: map[string]string{
			metadata.CommandAnnotationPlugin: "true",
		},
	})

	t.Run("built-in subcommand returns not found", func(t *testing.T) {
		markerPath := filepath.Join(t.TempDir(), "invoked")
		t.Setenv("DOCKER_TEST_PLUGIN_MARKER", markerPath)

		err := tryRunPluginHelp(dockerCli, root, []string{"swarm", "init", "--help"})
		assert.Assert(t, errdefs.IsNotFound(err), "expected not found error, got: %v", err)

		_, statErr := os.Stat(markerPath)
		assert.Assert(t, errors.Is(statErr, os.ErrNotExist), "docker-init plugin should not be invoked for built-in subcommand help")
	})

	t.Run("plugin command invokes plugin", func(t *testing.T) {
		markerPath := filepath.Join(t.TempDir(), "invoked")
		t.Setenv("DOCKER_TEST_PLUGIN_MARKER", markerPath)

		err := tryRunPluginHelp(dockerCli, root, []string{"init", "--help"})
		assert.NilError(t, err)

		_, statErr := os.Stat(markerPath)
		assert.NilError(t, statErr)
	})
}

func TestHelpWithMatchingPluginName(t *testing.T) {
	pluginDir := t.TempDir()
	buildFakePlugin(t, pluginDir, "init")

	executable, err := os.Executable()
	assert.NilError(t, err)

	tests := []struct {
		name              string
		args              []string
		wantPluginInvoked bool
		wantOutput        string
		notWantOutput     string
	}{
		{
			name:              "built-in subcommand help not delegated to matching plugin",
			args:              []string{"swarm", "init", "--help"},
			wantPluginInvoked: false,
			wantOutput:        "Initialize a swarm",
			notWantOutput:     "FAKE PLUGIN HELP",
		},
		{
			name:              "plugin command help still delegated to plugin",
			args:              []string{"init", "--help"},
			wantPluginInvoked: true,
			wantOutput:        "FAKE PLUGIN HELP",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			markerPath := filepath.Join(t.TempDir(), "invoked")
			payload, err := json.Marshal(tc.args)
			assert.NilError(t, err)

			cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestHelpWithMatchingPluginNameProcess$")
			cmd.Env = append(os.Environ(),
				"DOCKER_CONFIG="+t.TempDir(),
				"DOCKER_TEST_PLUGIN_DIR="+pluginDir,
				"DOCKER_TEST_PLUGIN_MARKER="+markerPath,
				"DOCKER_TEST_HELP_ARGS="+string(payload),
			)
			out, err := cmd.CombinedOutput()
			assert.NilError(t, err, "output: %s", string(out))

			_, statErr := os.Stat(markerPath)
			if tc.wantPluginInvoked {
				assert.NilError(t, statErr)
			} else {
				assert.Assert(t, errors.Is(statErr, os.ErrNotExist), "docker-init plugin should not be invoked for built-in subcommand help")
			}
			if tc.wantOutput != "" {
				assert.Check(t, is.Contains(string(out), tc.wantOutput))
			}
			if tc.notWantOutput != "" {
				assert.Check(t, !strings.Contains(string(out), tc.notWantOutput), "output: %s", string(out))
			}
		})
	}
}

func TestHelpWithMatchingPluginNameProcess(t *testing.T) {
	payload := os.Getenv("DOCKER_TEST_HELP_ARGS")
	if payload == "" {
		return
	}

	var helpArgs []string
	if err := json.Unmarshal([]byte(payload), &helpArgs); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	os.Args = append([]string{"docker"}, helpArgs...)

	var b bytes.Buffer
	dockerCli, err := command.NewDockerCli(
		command.WithBaseContext(context.Background()),
		command.WithInputStream(io.NopCloser(strings.NewReader(""))),
		command.WithCombinedStreams(&b),
	)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	tcmd := newDockerCommand(dockerCli)
	tcmd.SetArgs(helpArgs)
	cmd, args, err := tcmd.HandleGlobalFlags()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := tcmd.Initialize(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	// Set extra plugin dirs after Initialize(), which reloads the config file.
	dockerCli.ConfigFile().CLIPluginsExtraDirs = []string{os.Getenv("DOCKER_TEST_PLUGIN_DIR")}

	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	_, _ = io.Copy(os.Stdout, &b)
	os.Exit(0)
}
