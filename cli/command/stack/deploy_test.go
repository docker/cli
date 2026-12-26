package stack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/cli/cli/compose/convert"
	"github.com/docker/cli/cli/streams"
	"github.com/docker/cli/internal/test"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestDeployWithEmptyName(t *testing.T) {
	cmd := newDeployCommand(test.NewFakeCli(&fakeClient{}))
	cmd.SetArgs([]string{"'   '"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	assert.ErrorContains(t, cmd.Execute(), `invalid stack name: "'   '"`)
}

func TestDeployNoNewPrivileges(t *testing.T) {
	const compose = `version: "3.8"
services:
  app:
    image: example:1
    credential_spec:
      config: credentials
configs:
  credentials:
    external: true
`
	const secure = "    security_opt: [no-new-privileges=true]\n"
	for _, tc := range []struct {
		name     string
		version  string
		options  string
		override string
		update   bool
		enabled  bool
		warning  string
		reject   bool
	}{
		{name: "create", version: "1.44", options: secure, enabled: true},
		{name: "update with mixed options", version: "1.44", options: "    security_opt: [no-new-privileges, apparmor=example]\n", update: true, enabled: true, warning: "Ignoring unsupported security_opt entries for service \"app\"\n"},
		{name: "update clears explicit false", version: "1.44", options: "    security_opt: [no-new-privileges=false]\n", update: true},
		{name: "old API rejects enabled", version: "1.43", options: secure, reject: true},
		{name: "old API accepts interpolated false override", version: "1.43", options: secure, override: "no-new-privileges:${STACK_TEST_NNP}", update: true},
		{name: "old API accepts absent option", version: "1.43"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var spec swarm.ServiceSpec
			var written bool
			api := dockerTestTransport(func(req *http.Request) (*http.Response, error) {
				response := func(status int, body string) (*http.Response, error) {
					return &http.Response{
						StatusCode: status,
						Header:     http.Header{"Api-Version": {tc.version}},
						Body:       io.NopCloser(strings.NewReader(body)),
					}, nil
				}
				path := req.URL.Path
				if req.Method == http.MethodHead && path == "/_ping" {
					return response(http.StatusOK, "")
				}
				path, versioned := strings.CutPrefix(path, "/v"+tc.version)
				assert.Assert(t, versioned, "expected negotiated API version in %s", req.URL.Path)
				if req.Method == http.MethodGet && path == "/info" {
					return response(http.StatusOK, `{"Swarm":{"ControlAvailable":true}}`)
				}
				if tc.reject {
					t.Errorf("unexpected request after negotiation: %s %s", req.Method, path)
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, path)
				}

				switch req.Method + " " + path {
				case "GET /networks":
					return response(http.StatusOK, `[{"Name":"test_default"}]`)
				case "GET /configs":
					return response(http.StatusOK, `[{"ID":"credential-id","Spec":{"Name":"credentials"}}]`)
				case "GET /services":
					if tc.update {
						return response(http.StatusOK, `[{"ID":"service-id","Version":{"Index":2},"Spec":{"Name":"test_app","TaskTemplate":{"ContainerSpec":{"Image":"example:1","Privileges":{"NoNewPrivileges":true,"CredentialSpec":{"Config":"credential-id"}}}}}}]`)
					}
					return response(http.StatusOK, "[]")
				case "POST /services/create":
					assert.Check(t, !tc.update)
					assert.NilError(t, json.NewDecoder(req.Body).Decode(&spec))
					written = true
					return response(http.StatusCreated, `{"ID":"service-id"}`)
				case "POST /services/service-id/update":
					assert.Check(t, tc.update)
					assert.Check(t, is.Equal(req.URL.Query().Get("version"), "2"))
					assert.NilError(t, json.NewDecoder(req.Body).Decode(&spec))
					written = true
					return response(http.StatusOK, "{}")
				default:
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, path)
				}
			})

			apiClient, err := client.New(client.WithHTTPClient(&http.Client{Transport: api}))
			assert.NilError(t, err)
			dockerCLI := test.NewFakeCli(apiClient)
			input := strings.Replace(compose, "configs:\n", tc.options+"configs:\n", 1)
			args := []string{"--detach=true", "--resolve-image=never", "--prune"}
			if tc.override == "" {
				dockerCLI.SetIn(streams.NewIn(io.NopCloser(strings.NewReader(input))))
				args = append(args, "-c", "-")
			} else {
				t.Setenv("STACK_TEST_NNP", "false")
				dir := t.TempDir()
				base := filepath.Join(dir, "base.yaml")
				override := filepath.Join(dir, "override.yaml")
				assert.NilError(t, os.WriteFile(base, []byte(input), 0o600))
				overrideYAML := fmt.Sprintf("version: '3.8'\nservices:\n  app:\n    security_opt: [%q]\n", tc.override)
				assert.NilError(t, os.WriteFile(override, []byte(overrideYAML), 0o600))
				args = append(args, "-c", base, "-c", override)
			}
			cmd := newDeployCommand(dockerCLI)
			cmd.SetArgs(append(args, "test"))
			err = cmd.Execute()
			if tc.reject {
				assert.ErrorContains(t, err, "service app: no-new-privileges requires API 1.44 or later (negotiated API 1.43)")
				assert.Check(t, !written)
				return
			}
			assert.NilError(t, err)
			assert.Assert(t, written)
			container := spec.TaskTemplate.ContainerSpec
			assert.DeepEqual(t, container.Privileges, &swarm.Privileges{
				NoNewPrivileges: tc.enabled,
				CredentialSpec:  &swarm.CredentialSpec{Config: "credential-id"},
			})
			assert.DeepEqual(t, container.Configs, []*swarm.ConfigReference{{
				ConfigID:   "credential-id",
				ConfigName: "credentials",
				Runtime:    &swarm.ConfigReferenceRuntimeTarget{},
			}})
			assert.Equal(t, dockerCLI.ErrBuffer().String(), tc.warning)
		})
	}
}

// dockerTestTransport serves Engine API requests in memory for the deploy test.
type dockerTestTransport func(*http.Request) (*http.Response, error)

// RoundTrip hands the request to the test handler without contacting a daemon.
func (f dockerTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestPruneServices(t *testing.T) {
	ctx := context.Background()
	namespace := convert.NewNamespace("foo")
	services := map[string]struct{}{
		"new":  {},
		"keep": {},
	}
	apiClient := &fakeClient{services: []string{objectName("foo", "keep"), objectName("foo", "remove")}}
	dockerCli := test.NewFakeCli(apiClient)

	pruneServices(ctx, dockerCli, namespace, services)
	assert.Check(t, is.DeepEqual(buildObjectIDs([]string{objectName("foo", "remove")}), apiClient.removedServices))
}

// TestServiceUpdateResolveImageChanged tests that the service's
// image digest, and "ForceUpdate" is preserved if the image did not change in
// the compose file
func TestServiceUpdateResolveImageChanged(t *testing.T) {
	namespace := convert.NewNamespace("mystack")

	var receivedOptions client.ServiceUpdateOptions

	fakeCli := test.NewFakeCli(&fakeClient{
		serviceListFunc: func(options client.ServiceListOptions) (client.ServiceListResult, error) {
			return client.ServiceListResult{
				Items: []swarm.Service{
					{
						Spec: swarm.ServiceSpec{
							Annotations: swarm.Annotations{
								Name:   namespace.Name() + "_myservice",
								Labels: map[string]string{"com.docker.stack.image": "foobar:1.2.3"},
							},
							TaskTemplate: swarm.TaskSpec{
								ContainerSpec: &swarm.ContainerSpec{
									Image: "foobar:1.2.3@sha256:deadbeef",
								},
								ForceUpdate: 123,
							},
						},
					},
				},
			}, nil
		},
		serviceUpdateFunc: func(serviceID string, options client.ServiceUpdateOptions) (client.ServiceUpdateResult, error) {
			receivedOptions = options
			return client.ServiceUpdateResult{}, nil
		},
	})

	testcases := []struct {
		image                 string
		expectedQueryRegistry bool
		expectedImage         string
		expectedForceUpdate   uint64
	}{
		// Image not changed
		{
			image:                 "foobar:1.2.3",
			expectedQueryRegistry: false,
			expectedImage:         "foobar:1.2.3@sha256:deadbeef",
			expectedForceUpdate:   123,
		},
		// Image changed
		{
			image:                 "foobar:1.2.4",
			expectedQueryRegistry: true,
			expectedImage:         "foobar:1.2.4",
			expectedForceUpdate:   123,
		},
	}

	ctx := context.Background()

	for _, tc := range testcases {
		t.Run(tc.image, func(t *testing.T) {
			spec := map[string]swarm.ServiceSpec{
				"myservice": {
					TaskTemplate: swarm.TaskSpec{
						ContainerSpec: &swarm.ContainerSpec{
							Image: tc.image,
						},
					},
				},
			}
			_, err := deployServices(ctx, fakeCli, spec, namespace, false, resolveImageChanged)
			assert.NilError(t, err)
			assert.Check(t, is.Equal(receivedOptions.QueryRegistry, tc.expectedQueryRegistry))
			assert.Check(t, is.Equal(receivedOptions.Spec.TaskTemplate.ContainerSpec.Image, tc.expectedImage))
			assert.Check(t, is.Equal(receivedOptions.Spec.TaskTemplate.ForceUpdate, tc.expectedForceUpdate))

			receivedOptions = client.ServiceUpdateOptions{}
		})
	}
}
