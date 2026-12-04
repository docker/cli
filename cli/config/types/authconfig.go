package types

// AuthConfig contains authorization information for connecting to a Registry
type AuthConfig struct {
	Username string `json:"username,omitempty"`

	// Password is the password of Username, or a token used in its place,
	// such as a personal or organization access token, or the access token
	// of a secrets engine session.
	Password string `json:"password,omitempty"`

	// Auth is the base64-encoded "username:password" from config.json. It is
	// decoded into Username and Password when the file is loaded.
	Auth string `json:"auth,omitempty"`

	ServerAddress string `json:"serveraddress,omitempty"`

	// IdentityToken is an OAuth2 refresh token, which the daemon exchanges
	// for an access token.
	IdentityToken string `json:"identitytoken,omitempty"`

	// RegistryToken is a bearer token, which the daemon sends to the
	// registry as is.
	RegistryToken string `json:"registrytoken,omitempty"`
}
