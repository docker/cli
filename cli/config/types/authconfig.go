package types

import "github.com/moby/moby/api/types/registry"

// AuthConfig contains authorization information for connecting to a registry.
//
//go:fix inline
type AuthConfig = registry.AuthConfig
