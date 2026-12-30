// FIXME(thaJeztah): remove once we are a module; the go:build directive prevents go from downgrading language version to go1.16:
//go:build go1.26

package stack

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/docker/cli/cli"
	"github.com/docker/cli/cli/command"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
	"github.com/spf13/cobra"
)

// removeOptions holds docker stack remove options
type removeOptions struct {
	namespaces []string
	detach     bool
}

func newRemoveCommand(dockerCLI command.Cli) *cobra.Command {
	var opts removeOptions

	cmd := &cobra.Command{
		Use:     "rm [OPTIONS] STACK [STACK...]",
		Aliases: []string{"remove", "down"},
		Short:   "Remove one or more stacks",
		Args:    cli.RequiresMinArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.namespaces = args
			if err := validateStackNames(opts.namespaces); err != nil {
				return err
			}
			return runRemove(cmd.Context(), dockerCLI, opts)
		},
		ValidArgsFunction:     completeNames(dockerCLI),
		DisableFlagsInUseLine: true,
	}

	flags := cmd.Flags()
	flags.BoolVarP(&opts.detach, "detach", "d", true, "Do not wait for stack removal")
	return cmd
}

// runRemove is the swarm implementation of docker stack remove.
func runRemove(ctx context.Context, dockerCli command.Cli, opts removeOptions) error {
	apiClient := dockerCli.Client()

	var errs []error
	for _, namespace := range opts.namespaces {
		services, err := getStackServices(ctx, apiClient, namespace)
		if err != nil {
			return err
		}

		networks, err := getStackNetworks(ctx, apiClient, namespace)
		if err != nil {
			return err
		}

		secrets, err := getStackSecrets(ctx, apiClient, namespace)
		if err != nil {
			return err
		}

		configs, err := getStackConfigs(ctx, apiClient, namespace)
		if err != nil {
			return err
		}

		if len(services.Items)+len(networks.Items)+len(secrets.Items)+len(configs.Items) == 0 {
			_, _ = fmt.Fprintln(dockerCli.Err(), "Nothing found in stack:", namespace)
			continue
		}

		err = errors.Join(
			removeServices(ctx, dockerCli, services.Items),
			removeSecrets(ctx, dockerCli, secrets.Items),
			removeConfigs(ctx, dockerCli, configs.Items),
			removeNetworks(ctx, dockerCli, networks.Items),
		)
		if err != nil {
			// Report failures before waiting for any subsequent stacks.
			_, _ = fmt.Fprintln(dockerCli.Err(), err)
			errs = append(errs, cli.StatusError{
				Cause:      err,
				Status:     "failed to remove some resources from stack: " + namespace,
				StatusCode: 1,
			})
			continue
		}

		if !opts.detach {
			err = waitOnTasks(ctx, apiClient, namespace)
			if err != nil {
				errs = append(errs, fmt.Errorf("failed to wait on tasks of stack: %s: %w", namespace, err))
			}
		}
	}
	return errors.Join(errs...)
}

func removeServices(ctx context.Context, dockerCLI command.Cli, services []swarm.Service) error {
	slices.SortFunc(services, func(a, b swarm.Service) int {
		return cmp.Compare(a.Spec.Name, b.Spec.Name)
	})
	var errs []error
	for _, service := range services {
		_, _ = fmt.Fprintln(dockerCLI.Out(), "Removing service", service.Spec.Name)
		if _, err := dockerCLI.Client().ServiceRemove(ctx, service.ID, client.ServiceRemoveOptions{}); err != nil {
			errs = append(errs, fmt.Errorf("failed to remove service %s: %w", service.ID, err))
		}
	}
	return errors.Join(errs...)
}

func removeNetworks(ctx context.Context, dockerCLI command.Cli, networks []network.Summary) error {
	var errs []error
	for _, nw := range networks {
		_, _ = fmt.Fprintln(dockerCLI.Out(), "Removing network", nw.Name)
		if _, err := dockerCLI.Client().NetworkRemove(ctx, nw.ID, client.NetworkRemoveOptions{}); err != nil {
			errs = append(errs, fmt.Errorf("failed to remove network %s: %w", nw.ID, err))
		}
	}
	return errors.Join(errs...)
}

func removeSecrets(ctx context.Context, dockerCli command.Cli, secrets []swarm.Secret) error {
	var errs []error
	for _, secret := range secrets {
		_, _ = fmt.Fprintln(dockerCli.Out(), "Removing secret", secret.Spec.Name)
		if _, err := dockerCli.Client().SecretRemove(ctx, secret.ID, client.SecretRemoveOptions{}); err != nil {
			errs = append(errs, fmt.Errorf("failed to remove secret %s: %w", secret.ID, err))
		}
	}
	return errors.Join(errs...)
}

func removeConfigs(ctx context.Context, dockerCLI command.Cli, configs []swarm.Config) error {
	var errs []error
	for _, config := range configs {
		_, _ = fmt.Fprintln(dockerCLI.Out(), "Removing config", config.Spec.Name)
		if _, err := dockerCLI.Client().ConfigRemove(ctx, config.ID, client.ConfigRemoveOptions{}); err != nil {
			errs = append(errs, fmt.Errorf("failed to remove config %s: %w", config.ID, err))
		}
	}
	return errors.Join(errs...)
}

var numberedStates = map[swarm.TaskState]int64{
	swarm.TaskStateNew:       1,
	swarm.TaskStateAllocated: 2,
	swarm.TaskStatePending:   3,
	swarm.TaskStateAssigned:  4,
	swarm.TaskStateAccepted:  5,
	swarm.TaskStatePreparing: 6,
	swarm.TaskStateReady:     7,
	swarm.TaskStateStarting:  8,
	swarm.TaskStateRunning:   9,
	swarm.TaskStateComplete:  10,
	swarm.TaskStateShutdown:  11,
	swarm.TaskStateFailed:    12,
	swarm.TaskStateRejected:  13,
}

func terminalState(state swarm.TaskState) bool {
	return numberedStates[state] > numberedStates[swarm.TaskStateRunning]
}

func waitOnTasks(ctx context.Context, apiClient client.APIClient, namespace string) error {
	terminalStatesReached := 0
	for {
		res, err := getStackTasks(ctx, apiClient, namespace)
		if err != nil {
			return fmt.Errorf("failed to get tasks: %w", err)
		}

		for _, task := range res.Items {
			if terminalState(task.Status.State) {
				terminalStatesReached++
				break
			}
		}

		if terminalStatesReached == len(res.Items) {
			break
		}
	}
	return nil
}
