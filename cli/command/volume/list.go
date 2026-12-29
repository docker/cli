// FIXME(thaJeztah): remove once we are a module; the go:build directive prevents go from downgrading language version to go1.16:
//go:build go1.26

package volume

import (
	"context"
	"slices"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/command/formatter"
	flagsHelper "github.com/docker/cli/cli/flags"
	"github.com/docker/cli/opts"
	"github.com/fvbommel/sortorder"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"
	"github.com/spf13/cobra"
)

const (
	clusterTableFormat = "table {{.Name}}\t{{.Group}}\t{{.Driver}}\t{{.Availability}}\t{{.Status}}"
)

type listOptions struct {
	quiet   bool
	format  string
	cluster bool
	filter  opts.FilterOpt
}

func newListCommand(dockerCLI command.Cli) *cobra.Command {
	options := listOptions{filter: opts.NewFilterOpt()}

	cmd := &cobra.Command{
		Use:     "ls [OPTIONS]",
		Aliases: []string{"list"},
		Short:   "List volumes",
		Args:    cli.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(cmd.Context(), dockerCLI, options)
		},
		ValidArgsFunction:     cobra.NoFileCompletions,
		DisableFlagsInUseLine: true,
	}

	flags := cmd.Flags()
	flags.BoolVarP(&options.quiet, "quiet", "q", false, "Only display volume names")
	flags.StringVar(&options.format, "format", "", flagsHelper.FormatHelp)
	flags.VarP(&options.filter, "filter", "f", `Provide filter values (e.g. "dangling=true")`)
	flags.BoolVar(&options.cluster, "cluster", false, "Display only cluster volumes, and use cluster volume list formatting")
	_ = flags.SetAnnotation("cluster", "version", []string{"1.42"})
	_ = flags.SetAnnotation("cluster", "swarm", []string{"manager"})

	return cmd
}

func runList(ctx context.Context, dockerCLI command.Cli, options listOptions) error {
	apiClient := dockerCLI.Client()
	res, err := apiClient.VolumeList(ctx, client.VolumeListOptions{Filters: options.filter.Value()})
	if err != nil {
		return err
	}

	if options.cluster {
		// TODO(dperny): write server-side filter for cluster volumes.
		res.Items = slices.DeleteFunc(res.Items, func(vol volume.Volume) bool {
			return vol.ClusterVolume == nil
		})
	}

	format := options.format
	if format == "" {
		switch {
		case options.quiet:
			format = formatter.TableFormatKey
		case options.cluster:
			format = clusterTableFormat
		case dockerCLI.ConfigFile().VolumesFormat != "":
			format = dockerCLI.ConfigFile().VolumesFormat
		default:
			format = formatter.TableFormatKey
		}
	}

	slices.SortFunc(res.Items, func(a, b volume.Volume) int {
		return sortorder.NaturalCompare(a.Name, b.Name)
	})

	volumeCtx := formatter.Context{
		Output: dockerCLI.Out(),
		Format: formatter.NewVolumeFormat(format, options.quiet),
	}
	return formatter.VolumeWrite(volumeCtx, res.Items)
}
