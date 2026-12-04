package registryauth

import (
	"context"
	"os"
	"sync/atomic"

	"github.com/distribution/reference"
	"github.com/docker/cli/cli/config/configfile"
	"github.com/docker/cli/cli/config/types"
	"github.com/docker/cli/internal/secretsengine"
	"github.com/moby/moby/api/pkg/authconfig"
	registrytypes "github.com/moby/moby/api/types/registry"
)

type AuthConfigProvider interface {
	// GetAuthConfig for a repository from the credential store.
	GetAuthConfig(registryHostname string) (types.AuthConfig, error)
}

var engine atomic.Pointer[secretsengine.Provider]

func UseSecretsEngine() {
	engine.Store(secretsengine.New())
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
	authConfig, err := lookup(ctx, cfg, reference.Domain(registryRef))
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

func lookup(ctx context.Context, cfg AuthConfigProvider, registryHostname string) (types.AuthConfig, error) {
	if authConfig, ok := envAuthConfig(registryHostname); ok {
		return authConfig, nil
	}
	if p := engine.Load(); p != nil {
		if authConfig, ok := p.AuthConfig(ctx, registryHostname); ok {
			return authConfig, nil
		}
	}
	return cfg.GetAuthConfig(registryHostname)
}

func envAuthConfig(registryHostname string) (types.AuthConfig, bool) {
	if os.Getenv(configfile.DockerEnvConfigKey) == "" {
		return types.AuthConfig{}, false
	}
	authConfig, err := configfile.New("").GetAuthConfig(registryHostname)
	return authConfig, err == nil && authConfig.Username != ""
}
