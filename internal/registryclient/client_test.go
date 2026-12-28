//go:build go1.26

package registryclient

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/distribution/reference"
	"github.com/docker/cli/internal/registry"
	registrytypes "github.com/moby/moby/api/types/registry"
	"gotest.tools/v3/assert"
)

// Nothing listens on port 443 of 0.0.0.0, so HTTPS is refused right away. Plain
// HTTP requests reach the test server because it is set as the HTTP proxy.
func TestInsecureFallsBackToHTTPWhenHTTPSIsUnreachable(t *testing.T) {
	if conn, err := net.DialTimeout("tcp", "0.0.0.0:443", 200*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Skip("0.0.0.0:443 is unexpectedly listening")
	}

	var hosts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hosts = append(hosts, r.URL.Scheme+"://"+r.Host)
		w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	}))
	defer srv.Close()
	t.Setenv("HTTP_PROXY", srv.URL)
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "")

	noAuth := func(context.Context, string) registrytypes.AuthConfig { return registrytypes.AuthConfig{} }

	t.Run("non-official registry", func(t *testing.T) {
		ref, err := reference.ParseNormalizedNamed("0.0.0.0/lib/app:1")
		assert.NilError(t, err)

		for _, insecure := range []bool{false, true} {
			hosts = nil
			c := NewRegistryClient(noAuth, "test", insecure).(*client)
			ep, err := newDefaultRepositoryEndpoint(ref, insecure)
			assert.NilError(t, err)
			_, err = c.getRepositoryForReference(t.Context(), ref, ep)
			if insecure {
				assert.NilError(t, err)
				assert.DeepEqual(t, hosts, []string{"http://0.0.0.0"})
			} else {
				assert.ErrorContains(t, err, "https://0.0.0.0/v2/")
				assert.Equal(t, len(hosts), 0)
			}
		}
	})

	t.Run("official docker hub never falls back to plain HTTP on dial error", func(t *testing.T) {
		orig := registry.DefaultV2Registry
		registry.DefaultV2Registry = &url.URL{Scheme: "https", Host: "0.0.0.0"}
		t.Cleanup(func() {
			registry.DefaultV2Registry = orig
		})

		hosts = nil
		ref, err := reference.ParseNormalizedNamed("busybox:latest")
		assert.NilError(t, err)

		c := NewRegistryClient(noAuth, "test", true).(*client)
		ep, err := newDefaultRepositoryEndpoint(ref, true)
		assert.NilError(t, err)
		_, err = c.getRepositoryForReference(t.Context(), ref, ep)
		assert.ErrorContains(t, err, "https://0.0.0.0/v2/")
		assert.Equal(t, len(hosts), 0)
		assert.Equal(t, registry.DefaultV2Registry.Scheme, "https")
	})
}
