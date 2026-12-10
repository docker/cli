//go:build go1.26

package network

import (
	"bytes"
	"context"
	"net/netip"
	"testing"

	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"
)

func TestInspectIPAMConfigFormatting(t *testing.T) {
	subnet := netip.MustParsePrefix("172.20.0.0/16")
	gateway := netip.MustParseAddr("172.20.0.1")
	ipRange := netip.MustParsePrefix("172.20.1.0/24")

	inspectResult := func(r netip.Prefix) client.NetworkInspectResult {
		return client.NetworkInspectResult{
			Network: network.Inspect{
				Network: network.Network{
					Name: "test_net",
					IPAM: network.IPAM{
						Driver:  "default",
						Options: map[string]string{"foo": "bar"},
						Config: []network.IPAMConfig{{
							Subnet:  subnet,
							IPRange: r,
							Gateway: gateway,
						}},
					},
				},
			},
		}
	}

	run := func(t *testing.T, format string, r netip.Prefix) string {
		t.Helper()
		fake := &fakeClient{
			networkInspectFunc: func(context.Context, string, client.NetworkInspectOptions) (client.NetworkInspectResult, error) {
				return inspectResult(r), nil
			},
		}
		var out bytes.Buffer
		err := runInspect(context.Background(), fake, &out, inspectOptions{
			format: format,
			names:  []string{"test_net"},
		})
		assert.NilError(t, err)
		return out.String()
	}

	t.Run("unset IPRange renders empty", func(t *testing.T) {
		got := run(t, "{{.IPAM.Config}}", netip.Prefix{})
		assert.Check(t, cmp.Equal(got, "[{172.20.0.0/16  172.20.0.1 map[]}]\n"))
	})

	t.Run("set IPRange still renders", func(t *testing.T) {
		got := run(t, "{{.IPAM.Config}}", ipRange)
		assert.Check(t, cmp.Equal(got, "[{172.20.0.0/16 172.20.1.0/24 172.20.0.1 map[]}]\n"))
	})

	t.Run("json template unchanged for unset IPRange", func(t *testing.T) {
		got := run(t, "{{json .IPAM.Config}}", netip.Prefix{})
		assert.Check(t, cmp.Equal(got, "[{\"Subnet\":\"172.20.0.0/16\",\"Gateway\":\"172.20.0.1\"}]\n"))
	})

	t.Run("json template unchanged for set IPRange", func(t *testing.T) {
		got := run(t, "{{json .IPAM.Config}}", ipRange)
		assert.Check(t, cmp.Equal(got, "[{\"Subnet\":\"172.20.0.0/16\",\"IPRange\":\"172.20.1.0/24\",\"Gateway\":\"172.20.0.1\"}]\n"))
	})

	t.Run("other template fields still accessible", func(t *testing.T) {
		got := run(t, "{{.Name}}|{{.IPAM.Driver}}|{{.IPAM.Options}}", netip.Prefix{})
		assert.Check(t, cmp.Equal(got, "test_net|default|map[foo:bar]\n"))
	})
}
