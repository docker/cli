// FIXME(thaJeztah): remove once we are a module; the go:build directive prevents go from downgrading language version to go1.16:
//go:build go1.26

package stack

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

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

		// TODO(thaJeztah): change this "hasError" boolean to return a (multi-)error for each of these functions instead.
		hasError := removeServices(ctx, dockerCli, services.Items)

		if !opts.detach && !hasError {
			// Wait for the tasks of the services to stop before removing the
			// networks. The daemon accepts removing a network as soon as every
			// task attached to it is marked for removal, that is, while the
			// containers are still stopping; a task that terminates after one
			// of its networks is gone is never deallocated by the manager, and
			// the addresses it holds on its remaining networks (the ingress
			// network in particular) leak until the manager is restarted; see
			// https://github.com/moby/moby/issues/37338.
			if err := waitOnTasks(ctx, apiClient, namespace); err != nil {
				errs = append(errs, fmt.Errorf("failed to wait on tasks of stack: %s: %w", namespace, err))
			}
		}

		hasError = removeSecrets(ctx, dockerCli, secrets.Items) || hasError
		hasError = removeConfigs(ctx, dockerCli, configs.Items) || hasError
		hasError = removeNetworks(ctx, dockerCli, networks.Items) || hasError

		if hasError {
			errs = append(errs, errors.New("failed to remove some resources from stack: "+namespace))
		}
	}
	return errors.Join(errs...)
}

func removeServices(ctx context.Context, dockerCLI command.Cli, services []swarm.Service) bool {
	slices.SortFunc(services, func(a, b swarm.Service) int {
		return cmp.Compare(a.Spec.Name, b.Spec.Name)
	})
	var hasError bool
	for _, service := range services {
		_, _ = fmt.Fprintln(dockerCLI.Out(), "Removing service", service.Spec.Name)
		if _, err := dockerCLI.Client().ServiceRemove(ctx, service.ID, client.ServiceRemoveOptions{}); err != nil {
			hasError = true
			_, _ = fmt.Fprintf(dockerCLI.Err(), "Failed to remove service %s: %s\n", service.ID, err)
		}
	}
	return hasError
}

func removeNetworks(ctx context.Context, dockerCLI command.Cli, networks []network.Summary) bool {
	var hasError bool
	for _, nw := range networks {
		_, _ = fmt.Fprintln(dockerCLI.Out(), "Removing network", nw.Name)
		if _, err := dockerCLI.Client().NetworkRemove(ctx, nw.ID, client.NetworkRemoveOptions{}); err != nil {
			hasError = true
			_, _ = fmt.Fprintf(dockerCLI.Err(), "Failed to remove network %s: %s\n", nw.ID, err)
		}
	}
	return hasError
}

func removeSecrets(ctx context.Context, dockerCli command.Cli, secrets []swarm.Secret) bool {
	var hasError bool
	for _, secret := range secrets {
		_, _ = fmt.Fprintln(dockerCli.Out(), "Removing secret", secret.Spec.Name)
		if _, err := dockerCli.Client().SecretRemove(ctx, secret.ID, client.SecretRemoveOptions{}); err != nil {
			hasError = true
			_, _ = fmt.Fprintf(dockerCli.Err(), "Failed to remove secret %s: %s\n", secret.ID, err)
		}
	}
	return hasError
}

func removeConfigs(ctx context.Context, dockerCLI command.Cli, configs []swarm.Config) bool {
	var hasError bool
	for _, config := range configs {
		_, _ = fmt.Fprintln(dockerCLI.Out(), "Removing config", config.Spec.Name)
		if _, err := dockerCLI.Client().ConfigRemove(ctx, config.ID, client.ConfigRemoveOptions{}); err != nil {
			hasError = true
			_, _ = fmt.Fprintf(dockerCLI.Err(), "Failed to remove config %s: %s\n", config.ID, err)
		}
	}
	return hasError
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

// taskPollInterval is the pause between two polls of the task list while
// waiting for the tasks of a stack to stop.
const taskPollInterval = 200 * time.Millisecond

// waitOnTasks blocks until every task of the stack has reached a terminal
// state or has been removed, or until ctx is done.
func waitOnTasks(ctx context.Context, apiClient client.APIClient, namespace string) error {
	for {
		res, err := getStackTasks(ctx, apiClient, namespace)
		if err != nil {
			return fmt.Errorf("failed to get tasks: %w", err)
		}

		if !slices.ContainsFunc(res.Items, func(task swarm.Task) bool {
			return !terminalState(task.Status.State)
		}) {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(taskPollInterval):
		}
	}
}
