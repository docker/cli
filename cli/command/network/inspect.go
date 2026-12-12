// FIXME(thaJeztah): remove once we are a module; the go:build directive prevents go from downgrading language version to go1.16:
//go:build go1.26

package network

import (
	"context"
	"io"
	"net/netip"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/command/completion"
	"github.com/docker/cli/cli/command/inspect"
	flagsHelper "github.com/docker/cli/cli/flags"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/spf13/cobra"
)

type inspectOptions struct {
	format  string
	names   []string
	verbose bool
}

func newInspectCommand(dockerCLI command.Cli) *cobra.Command {
	var opts inspectOptions
	cmd := &cobra.Command{
		Use:   "inspect [OPTIONS] NETWORK [NETWORK...]",
		Short: "Display detailed information on one or more networks",
		Args:  cli.RequiresMinArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.names = args
			return runInspect(cmd.Context(), dockerCLI.Client(), dockerCLI.Out(), opts)
		},
		ValidArgsFunction:     completion.NetworkNames(dockerCLI),
		DisableFlagsInUseLine: true,
	}
	cmd.Flags().StringVarP(&opts.format, "format", "f", "", flagsHelper.InspectFormatHelp)
	cmd.Flags().BoolVarP(&opts.verbose, "verbose", "v", false, "Verbose output for diagnostics")
	return cmd
}

func runInspect(ctx context.Context, apiClient client.NetworkAPIClient, output io.Writer, opts inspectOptions) error {
	return inspect.Inspect(output, opts.names, opts.format, func(name string) (any, []byte, error) {
		res, err := apiClient.NetworkInspect(ctx, name, client.NetworkInspectOptions{Verbose: opts.verbose})
		if err != nil {
			return nil, nil, err
		}
		return newInspectView(res.Network), res.Raw, nil
	})
}

// inspectView wraps an inspected network so that template formatting can
// render an unset IPRange as empty instead of netip.Prefix's "invalid Prefix".
// All other fields are forwarded unchanged.
type inspectView struct {
	network.Inspect
	IPAM inspectIPAM
}

type inspectIPAM struct {
	Driver  string
	Options map[string]string
	Config  []inspectIPAMConfig
}

// inspectIPAMConfig mirrors network.IPAMConfig, except that IPRange uses a
// wrapper with an empty String() for an unset prefix. The JSON tags are kept
// in sync with the API type so {{json .IPAM.Config}} output is unchanged.
type inspectIPAMConfig struct {
	Subnet     netip.Prefix          `json:"Subnet,omitzero"`
	IPRange    inspectIPRange        `json:"IPRange,omitzero"`
	Gateway    netip.Addr            `json:"Gateway,omitzero"`
	AuxAddress map[string]netip.Addr `json:"AuxiliaryAddresses,omitempty"`
}

type inspectIPRange struct {
	netip.Prefix
}

func (p inspectIPRange) String() string {
	if !p.IsValid() {
		return ""
	}
	return p.Prefix.String()
}

// IsZero keeps the omitzero behavior of the original netip.Prefix field.
func (p inspectIPRange) IsZero() bool {
	return !p.IsValid()
}

func newInspectView(nw network.Inspect) inspectView {
	view := inspectView{
		Inspect: nw,
		IPAM: inspectIPAM{
			Driver:  nw.IPAM.Driver,
			Options: nw.IPAM.Options,
		},
	}
	for _, cfg := range nw.IPAM.Config {
		view.IPAM.Config = append(view.IPAM.Config, inspectIPAMConfig{
			Subnet:     cfg.Subnet,
			IPRange:    inspectIPRange{Prefix: cfg.IPRange},
			Gateway:    cfg.Gateway,
			AuxAddress: cfg.AuxAddress,
		})
	}
	return view
}
