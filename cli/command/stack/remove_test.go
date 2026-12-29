package stack

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func fakeClientForRemoveStackTest() *fakeClient {
	allServices := []string{
		objectName("foo", "service1"),
		objectName("foo", "service2"),
		objectName("bar", "service1"),
		objectName("bar", "service2"),
	}
	allNetworks := []string{
		objectName("foo", "network1"),
		objectName("bar", "network1"),
	}
	allSecrets := []string{
		objectName("foo", "secret1"),
		objectName("foo", "secret2"),
		objectName("bar", "secret1"),
	}
	allConfigs := []string{
		objectName("foo", "config1"),
		objectName("foo", "config2"),
		objectName("bar", "config1"),
	}
	return &fakeClient{
		services: allServices,
		networks: allNetworks,
		secrets:  allSecrets,
		configs:  allConfigs,
	}
}

func TestRemoveWithEmptyName(t *testing.T) {
	cmd := newRemoveCommand(test.NewFakeCli(&fakeClient{}))
	cmd.SetArgs([]string{"good", "'   '", "alsogood"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	assert.ErrorContains(t, cmd.Execute(), `invalid stack name: "'   '"`)
}

func TestRemoveStackRemovesEverything(t *testing.T) {
	apiClient := fakeClientForRemoveStackTest()
	cmd := newRemoveCommand(test.NewFakeCli(apiClient))
	cmd.SetArgs([]string{"foo", "bar"})

	assert.NilError(t, cmd.Execute())
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.services), apiClient.removedServices))
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.networks), apiClient.removedNetworks))
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.secrets), apiClient.removedSecrets))
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.configs), apiClient.removedConfigs))
}

func TestRemoveStackSkipEmpty(t *testing.T) {
	allServices := []string{objectName("bar", "service1"), objectName("bar", "service2")}
	allServiceIDs := buildObjectIDs(allServices)

	allNetworks := []string{objectName("bar", "network1")}
	allNetworkIDs := buildObjectIDs(allNetworks)

	allSecrets := []string{objectName("bar", "secret1")}
	allSecretIDs := buildObjectIDs(allSecrets)

	allConfigs := []string{objectName("bar", "config1")}
	allConfigIDs := buildObjectIDs(allConfigs)

	apiClient := &fakeClient{
		services: allServices,
		networks: allNetworks,
		secrets:  allSecrets,
		configs:  allConfigs,
	}
	fakeCli := test.NewFakeCli(apiClient)
	cmd := newRemoveCommand(fakeCli)
	cmd.SetArgs([]string{"foo", "bar"})

	assert.NilError(t, cmd.Execute())
	expectedList := []string{
		"Removing service bar_service1",
		"Removing service bar_service2",
		"Removing secret bar_secret1",
		"Removing config bar_config1",
		"Removing network bar_network1\n",
	}
	assert.Check(t, is.Equal(strings.Join(expectedList, "\n"), fakeCli.OutBuffer().String()))
	assert.Check(t, is.Contains(fakeCli.ErrBuffer().String(), "Nothing found in stack: foo\n"))
	assert.Check(t, is.DeepEqual(allServiceIDs, apiClient.removedServices))
	assert.Check(t, is.DeepEqual(allNetworkIDs, apiClient.removedNetworks))
	assert.Check(t, is.DeepEqual(allSecretIDs, apiClient.removedSecrets))
	assert.Check(t, is.DeepEqual(allConfigIDs, apiClient.removedConfigs))
}

func TestRemoveContinueAfterError(t *testing.T) {
	apiClient := fakeClientForRemoveStackTest()
	serviceErr := errors.New("denied")
	networkErr := errors.New("in use")
	apiClient.serviceRemoveFunc = func(id string) (client.ServiceRemoveResult, error) {
		apiClient.removedServices = append(apiClient.removedServices, id)
		if strings.HasPrefix(id, "ID-foo_") {
			return client.ServiceRemoveResult{}, serviceErr
		}
		return client.ServiceRemoveResult{}, nil
	}
	apiClient.networkRemoveFunc = func(id string) error {
		apiClient.removedNetworks = append(apiClient.removedNetworks, id)
		if id == "ID-foo_network1" {
			return networkErr
		}
		return nil
	}
	fakeCli := test.NewFakeCli(apiClient)
	cmd := newRemoveCommand(fakeCli)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"foo", "bar"})

	err := cmd.Execute()
	assert.ErrorIs(t, err, serviceErr)
	assert.ErrorIs(t, err, networkErr)
	assert.Error(t, err, "failed to remove some resources from stack: foo")
	assert.Check(t, is.Equal(fakeCli.ErrBuffer().String(), strings.Join([]string{
		"failed to remove service ID-foo_service1: denied",
		"failed to remove service ID-foo_service2: denied",
		"failed to remove network ID-foo_network1: in use\n",
	}, "\n")))
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.services), apiClient.removedServices))
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.networks), apiClient.removedNetworks))
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.secrets), apiClient.removedSecrets))
	assert.Check(t, is.DeepEqual(buildObjectIDs(apiClient.configs), apiClient.removedConfigs))
}
