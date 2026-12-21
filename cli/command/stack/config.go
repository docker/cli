package stack

import (
	"io"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/cli/command"
	composeLoader "github.com/docker/cli/cli/compose/loader"
	composetypes "github.com/docker/cli/cli/compose/types"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"
)

// configOptions holds docker stack config options
type configOptions struct {
	composeFiles      []string
	skipInterpolation bool
}

func newConfigCommand(dockerCLI command.Cli) *cobra.Command {
	var opts configOptions

	cmd := &cobra.Command{
		Use:   "config [OPTIONS]",
		Short: "Outputs the final config file, after doing merges and interpolations",
		Args:  cli.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			configDetails, err := getConfigDetails(opts.composeFiles, dockerCLI.In())
			if err != nil {
				return err
			}

			cfg, err := outputConfig(configDetails, opts.skipInterpolation)
			if err != nil {
				return err
			}

			_, err = io.WriteString(dockerCLI.Out(), cfg)
			return err
		},
		ValidArgsFunction:     cobra.NoFileCompletions,
		DisableFlagsInUseLine: true,
	}

	flags := cmd.Flags()
	flags.StringSliceVarP(&opts.composeFiles, "compose-file", "c", []string{}, `Path to a Compose file, or "-" to read from stdin`)
	flags.BoolVar(&opts.skipInterpolation, "skip-interpolation", false, "Skip interpolation and output only merged config")
	return cmd
}

// outputConfig returns the merged and interpolated config file
func outputConfig(configFiles composetypes.ConfigDetails, skipInterpolation bool) (string, error) {
	optsFunc := func(opts *composeLoader.Options) {
		opts.SkipInterpolation = skipInterpolation
	}
	config, err := composeLoader.Load(configFiles, optsFunc)
	if err != nil {
		return "", err
	}

	out, err := yaml.Dump(&config, yaml.WithV3Defaults(), yaml.WithIndent(2), yaml.WithLineWidth(-1))
	if err != nil {
		return "", err
	}
	return string(out), nil
}
