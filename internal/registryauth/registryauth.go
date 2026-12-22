package registryauth

import (
	"context"

	"github.com/distribution/reference"
	"github.com/docker/cli/v29/cli/config/types"
	"github.com/moby/moby/api/pkg/authconfig"
	registrytypes "github.com/moby/moby/api/types/registry"
)

type AuthConfigProvider interface {
	// GetAuthConfig for a repository from the credential store.
	GetAuthConfig(registryHostname string) (types.AuthConfig, error)
}

// Encoded retrieves an encoded auth token given a
// complete image reference. The auth configuration is serialized as a
// base64url encoded ([RFC 4648, Section 5]) JSON string for sending through
// the "X-Registry-Auth" header.
//
// [RFC 4648, Section 5]: https://tools.ietf.org/html/rfc4648#section-5
func Encoded(ctx context.Context, cfg AuthConfigProvider, image string) (string, error) {
	registryRef, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", err
	}
	authConfig, err := cfg.GetAuthConfig(reference.Domain(registryRef))
	if err != nil {
		return "", err
	}

	return authconfig.Encode(registrytypes.AuthConfig{
		Username:      authConfig.Username,
		Password:      authConfig.Password,
		ServerAddress: authConfig.ServerAddress,
		Auth:          authConfig.Auth,
		IdentityToken: authConfig.IdentityToken,
		RegistryToken: authConfig.RegistryToken,
	})
}
